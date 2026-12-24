import { describe, it, expect, afterEach, beforeEach, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import source from './AttachmentPdfPreview.svelte?raw';
import layerSource from './PdfLinkLayer.svelte?raw';
import policySource from '#lib/attachments/pdfLinks.ts?raw';
import AttachmentPdfPreview from './AttachmentPdfPreview.svelte';
import { PDF_MAX_PIXELS } from '#lib/attachments/pdfRenderSize.ts';

// TASK-4075 U4/U5. jsdom cannot run pdf.js, so it is mocked at the module
// boundary, but the mock keeps the one behaviour the component's correctness
// depends on: getDocument DETACHES the buffer it is handed (measured on the real
// library: byteLength reads 0 afterwards).
const pdf = vi.hoisted(() => {
	class PDFWorker {
		destroyed = false;
		promise = state.ready;
		constructor() {
			state.workers.push(this);
		}
		destroy() {
			this.destroyed = true;
		}
	}
	class TextLayer {
		canceled = false;
		constructor(readonly options: {
			container: HTMLElement;
			viewport: { scale: number };
			textContentSource: { items: { str: string }[] };
		}) {
			state.layers.push(this);
		}
		render() {
			const span = document.createElement('span');
			span.textContent = this.options.textContentSource.items[0].str;
			this.options.container.append(span);
			return state.textRender ?? Promise.resolve();
		}
		cancel() {
			this.canceled = true;
		}
	}
	const state = {
		workers: [] as PDFWorker[],
		ready: Promise.resolve(),
		tasks: [] as { destroyed: boolean; params: Record<string, unknown> }[],
		numPages: 3,
		pages: [] as [number, number][],
		renders: [] as { page: number; canvas: HTMLCanvasElement; scale: number; cancelled: boolean }[],
		cleanups: 0,
		fail: null as null | { name: string },
		pageSize: { width: 612, height: 792 },
		open: undefined as Promise<void> | undefined,
		getPage: new Map<number, Promise<void>>(),
		render: new Map<number, Promise<void>>(),
		textRequests: [] as unknown[],
		extraction: undefined as Promise<void> | undefined,
		textRender: undefined as Promise<void> | undefined,
		getAnnotations: vi.fn<() => Promise<unknown[]>>(),
		getDestination: vi.fn<(id: string) => Promise<unknown[] | null>>(),
		getPageIndex: vi.fn<(ref: unknown) => Promise<number>>(),
		layers: [] as TextLayer[],
		destroy: new Map<number, Promise<void>>()
	};
	const getDocument = (params: { data: Uint8Array }) => {
		const task = { destroyed: false, params: params as unknown as Record<string, unknown> };
		const documentNo = state.tasks.push(task);
		let currentPage = 0;
		// Detach, as the real one does. structuredClone with transfer detaches the source.
		structuredClone(params.data.buffer, { transfer: [params.data.buffer] });
		const doc = {
			numPages: state.numPages,
			getDestination: state.getDestination,
			getPageIndex: state.getPageIndex,
			getPage: async (page: number) => {
				currentPage = page;
				state.pages.push([documentNo, page]);
				await state.getPage.get(page);
				return {
					getViewport: ({ scale }: { scale: number }) => ({
						scale,
						userUnit: 2,
						width: state.pageSize.width * scale,
						height: state.pageSize.height * scale,
						convertToViewportPoint: (x: number, y: number) => [x * scale, (state.pageSize.height - y) * scale]
					}),
					getAnnotations: state.getAnnotations,
					getTextContent: async (options: unknown) => {
						state.textRequests.push(options);
						await state.extraction;
						return { items: [{ str: `Page ${page}` }], styles: {}, lang: 'en' };
					},
					render: ({ canvas, viewport }: { canvas: HTMLCanvasElement; viewport: { width: number } }) => {
						const rec = { page, canvas, scale: viewport.width / state.pageSize.width, cancelled: false };
						state.renders.push(rec);
						return { promise: state.render.get(page) ?? Promise.resolve(), cancel: () => (rec.cancelled = true) };
					},
					cleanup: () => {
						state.cleanups++;
					}
				};
			}
		};
		return {
			promise: state.fail
				? Promise.reject(Object.assign(new Error('x'), state.fail))
				: Promise.resolve(state.open).then(() => doc),
			destroy: async () => {
				task.destroyed = true;
				await state.destroy.get(currentPage);
			}
		};
	};
	return { state, PDFWorker, TextLayer, getDocument, GlobalWorkerOptions: {} as { workerSrc?: string } };
});
vi.mock('pdfjs-dist', () => pdf);
vi.mock('pdfjs-dist/build/pdf.worker.min.mjs?url', () => ({ default: '/_app/immutable/assets/pdf.worker.min-HASH.mjs' }));

let component: ReturnType<typeof mount> | undefined;
const props = $state<{ bytes: Uint8Array; compact?: boolean; label?: string }>({ bytes: new Uint8Array(0) });

const settle = async () => {
	for (let i = 0; i < 12; i++) {
		await Promise.resolve();
		if (vi.isFakeTimers()) await vi.advanceTimersByTimeAsync(0);
		else await new Promise((r) => setTimeout(r, 0));
		flushSync();
	}
};

function pdfBytes(n = 64): Uint8Array {
	return new Uint8Array(n).fill(0x25);
}

async function open(bytes = pdfBytes(), extra: { compact?: boolean } = {}) {
	props.bytes = bytes;
	props.compact = extra.compact ?? false;
	component = mount(AttachmentPdfPreview, { target: document.body, props });
	flushSync();
	await settle();
}

const q = <T extends Element = HTMLElement>(sel: string) => document.querySelector<T>(sel)!;
const button = (label: string) => q<HTMLButtonElement>(`button[aria-label="${label}"]`);
const status = () => document.querySelector('.attachment-pdf-sr')?.textContent?.trim();

const never = new Promise<void>(() => {});
let resize: (entries: { target: Element }[]) => void;

beforeEach(() => {
	// Svelte shares one observer across every clientWidth binding.
	vi.stubGlobal('ResizeObserver', class {
		constructor(callback: typeof resize) { resize = callback; }
		observe() {}
		unobserve() {}
		disconnect() {}
	});
	pdf.state.workers.length = 0;
	pdf.state.ready = Promise.resolve();
	pdf.state.pages.length = 0;
	pdf.state.open = undefined;
	pdf.state.getPage.clear();
	pdf.state.render.clear();
	pdf.state.textRequests.length = 0;
	pdf.state.extraction = undefined;
	pdf.state.textRender = undefined;
	pdf.state.getAnnotations.mockReset().mockResolvedValue([]);
	pdf.state.getDestination.mockReset().mockResolvedValue(null);
	pdf.state.getPageIndex.mockReset().mockResolvedValue(2);
	pdf.state.layers.length = 0;
	pdf.state.destroy.clear();
	pdf.state.tasks.length = 0;
	pdf.state.renders.length = 0;
	pdf.state.cleanups = 0;
	pdf.state.numPages = 3;
	pdf.state.fail = null;
	pdf.state.pageSize = { width: 612, height: 792 };
	// jsdom has no layout: give the scroll region a width so the render effect runs.
	Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 800 });
});

afterEach(async () => {
	if (component) await unmount(component);
	component = undefined;
	document.body.replaceChildren();
	// @ts-expect-error restore jsdom's own accessor
	delete HTMLElement.prototype.clientWidth;
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

describe('AttachmentPdfPreview — pdf.js options (U4)', () => {
	it('opens with local decoder and font assets and no document URL or scripting', async () => {
		await open();
		expect(pdf.state.tasks).toHaveLength(1);
		const p = pdf.state.tasks[0].params;
		expect(Object.keys(p).sort()).toEqual([
			'cMapPacked', 'cMapUrl', 'data', 'maxImageSize', 'standardFontDataUrl', 'useWasm', 'wasmUrl', 'worker'
		]);
		expect(p.worker).toBeInstanceOf(pdf.PDFWorker);
		expect(p.maxImageSize).toBe(64 * 1024 * 1024);
		expect(p.useWasm).toBe(false);
		expect(p.url).toBeUndefined();
		expect(p.enableScripting).toBeUndefined();
		// Absolute, own-origin, fixed path ending in a slash (the worker concatenates the file name).
		expect(p.cMapUrl).toBe(`${location.origin}/_app/pdfjs/cmaps/`);
		expect(p.cMapPacked).toBe(true);
		expect(p.standardFontDataUrl).toBe(`${location.origin}/_app/pdfjs/standard_fonts/`);
		expect(p.wasmUrl).toBe(`${location.origin}/_app/pdfjs/`);
		expect(pdf.GlobalWorkerOptions.workerSrc).toBe('/_app/immutable/assets/pdf.worker.min-HASH.mjs');
	});

	it("hands pdf.js a COPY: the loader's buffer is still full-length after the open", async () => {
		const bytes = pdfBytes(64);
		await open(bytes);
		expect(pdf.state.tasks).toHaveLength(1);
		expect(bytes.byteLength).toBe(64);
		expect(bytes[0]).toBe(0x25);
	});
});

describe('AttachmentPdfPreview — paging (U4)', () => {
	it('shows Page N of M and walks forward and back, clamping at both ends', async () => {
		await open();
		expect(status()).toBe('Page 1 of 3');
		expect(button('Previous page').disabled).toBe(true);
		button('Next page').click();
		flushSync();
		expect(status()).toBe('Page 2 of 3');
		button('Next page').click();
		flushSync();
		expect(status()).toBe('Page 3 of 3');
		expect(button('Next page').disabled).toBe(true);
		button('Next page').click();
		flushSync();
		expect(status()).toBe('Page 3 of 3');
		button('Previous page').click();
		button('Previous page').click();
		flushSync();
		expect(status()).toBe('Page 1 of 3');
		button('Previous page').click();
		flushSync();
		expect(status()).toBe('Page 1 of 3');
	});

	it('jumps with the page-number box and clamps an out-of-range or junk entry', async () => {
		await open();
		const input = q<HTMLInputElement>('.attachment-pdf-page-input');
		const commit = (v: string) => {
			input.value = v;
			input.dispatchEvent(new Event('input', { bubbles: true }));
			input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
			flushSync();
		};
		commit('2');
		expect(status()).toBe('Page 2 of 3');
		commit('99');
		expect(status()).toBe('Page 3 of 3');
		expect(input.value).toBe('3');
		commit('0');
		expect(status()).toBe('Page 1 of 3');
		commit('abc');
		expect(status()).toBe('Page 1 of 3');
		expect(input.value).toBe('1');
	});

	it('pageBy() pages the document, clamped (the Lightbox PageUp/PageDown path)', async () => {
		const inst = mount(AttachmentPdfPreview, { target: document.body, props: { bytes: pdfBytes() } });
		flushSync();
		await settle();
		const api = inst as unknown as { pageBy(d: number): void };
		api.pageBy(1);
		flushSync();
		expect(status()).toBe('Page 2 of 3');
		api.pageBy(-5);
		flushSync();
		expect(status()).toBe('Page 1 of 3');
		await unmount(inst);
	});
});

const link = { annotationType: 2, subtype: 'Link', rect: [0, 396, 306, 792] };
const linkLayer = () => q('.attachment-pdf-links');

describe('AttachmentPdfPreview — links', () => {
	it('requests display annotations after text renders and binds only honored links', async () => {
		const text = Promise.withResolvers<void>();
		pdf.state.textRender = text.promise;
		const href = 'https://example.test/path';
		pdf.state.getAnnotations.mockResolvedValue([
			{ ...link, url: href }, { ...link, url: 'javascript:alert(1)' }, { ...link, dest: [1] },
			{ ...link, action: 'NextPage' }, { ...link, action: 'Print' }, { ...link, annotationType: 1, url: href }
		]);
		await open();
		expect(pdf.state.getAnnotations).not.toHaveBeenCalled();
		text.resolve();
		await settle();
		expect(pdf.state.getAnnotations.mock.calls).toEqual([[{ intent: 'display' }]]);
		expect(linkLayer().children).toHaveLength(3);
		const anchor = linkLayer().querySelector('a')!;
		expect(anchor.getAttribute('href')).toBe(href);
		expect(anchor.getAttribute('target')).toBe('_blank');
		expect(anchor.getAttribute('rel')).toBe('noopener noreferrer nofollow');
		expect(anchor.getAttribute('referrerpolicy')).toBe('no-referrer');
		expect(anchor.getAttribute('data-sveltekit-preload-data')).toBe('off');
		expect(anchor.title).toBe(href);
		expect(anchor.getAttribute('aria-label')).toBe(`Open link: ${href}`);
		expect(anchor.style.width).toBe('50%');
		expect(linkLayer().querySelectorAll('button[type="button"]')).toHaveLength(2);
	});

	it('jumps to a named destination and navigates relative to the current page', async () => {
		const ref = { num: 7, gen: 0 };
		pdf.state.getDestination.mockResolvedValue([ref]);
		pdf.state.getAnnotations.mockResolvedValue([
			{ ...link, dest: 'end' }, { ...link, action: 'NextPage' }, { ...link, action: 'PrevPage' },
			{ ...link, action: 'FirstPage' }, { ...link, action: 'LastPage' }
		]);
		await open();
		expect(pdf.state.getPageIndex).toHaveBeenCalledWith(ref);
		for (const [label, n] of [
			['Go to page 3', 3], ['Previous page', 2], ['Next page', 3], ['First page', 1], ['Last page', 3]
		]) {
			linkLayer().querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)!.click();
			await settle();
			expect(status()).toBe(`Page ${n} of 3`);
		}
	});
});

describe('AttachmentPdfPreview — selectable text', () => {
	it('builds text at CSS scale after the canvas finishes and before cleanup', async () => {
		vi.stubGlobal('devicePixelRatio', 2);
		const canvas = Promise.withResolvers<void>();
		const text = Promise.withResolvers<void>();
		pdf.state.render.set(1, canvas.promise);
		pdf.state.textRender = text.promise;
		await open();
		expect(pdf.state.textRequests).toEqual([]);
		expect(pdf.state.layers).toHaveLength(0);
		canvas.resolve();
		await settle();
		expect(pdf.state.textRequests).toEqual([{ includeMarkedContent: false }]);
		const { container, viewport } = pdf.state.layers[0].options;
		expect(container).toBe(q('.attachment-pdf-page .textLayer[translate="no"]'));
		expect(viewport.scale).toBe(800 / 612);
		expect(container.style.getPropertyValue('--total-scale-factor')).toBe(String(2 * viewport.scale));
		expect(pdf.state.cleanups).toBe(0);
		expect(container.querySelector('.endOfContent')).toBeNull();
		text.resolve();
		await settle();
		expect(container.lastElementChild?.className).toBe('endOfContent');
		expect(pdf.state.cleanups).toBe(1);
	});

	it.each(['Next page', 'Zoom in'])('clears the old layer before drawing after %s', async (label) => {
		pdf.state.getAnnotations.mockResolvedValueOnce([{ ...link, dest: [1] }]);
		await open();
		expect(linkLayer().children).toHaveLength(1);
		const layer = pdf.state.layers[0];
		expect(layer.options.container.textContent).toBe('Page 1');
		button(label).click();
		flushSync();
		expect(layer.canceled).toBe(true);
		expect(linkLayer().children).toHaveLength(0);
		expect(layer.options.container.childNodes).toHaveLength(0);
		expect(pdf.state.renders).toHaveLength(1);
		await settle();
		expect(pdf.state.layers).toHaveLength(2);
		expect(layer.options.container.textContent).toBe(label === 'Next page' ? 'Page 2' : 'Page 1');
	});

	it('copies only plain text with null characters removed', async () => {
		await open();
		const span = q('.textLayer span');
		span.textContent = 'a\0b\0c';
		const selection = window.getSelection()!;
		selection.selectAllChildren(span);
		const copy = new Event('copy', { bubbles: true, cancelable: true });
		const setData = vi.fn();
		Object.defineProperty(copy, 'clipboardData', { value: { setData } });
		span.dispatchEvent(copy);
		expect(setData.mock.calls).toEqual([['text/plain', 'abc']]);
		expect(copy.defaultPrevented).toBe(true);
	});
});

describe('AttachmentPdfPreview — render caps (U4, Q4)', () => {
	it('renders the current page to the canvas and releases it with page.cleanup()', async () => {
		await open();
		expect(pdf.state.renders.length).toBeGreaterThanOrEqual(1);
		expect(pdf.state.renders[0].canvas).toBe(q('canvas'));
		expect(pdf.state.cleanups).toBeGreaterThanOrEqual(1);
		const before = pdf.state.cleanups;
		button('Next page').click();
		flushSync();
		await settle();
		expect(pdf.state.cleanups).toBeGreaterThan(before);
	});

	it('caps the backing store at DPR 2 and 16 MP even when zoomed in on a DPR-3 screen', async () => {
		vi.stubGlobal('devicePixelRatio', 3);
		await open();
		const canvas = q<HTMLCanvasElement>('canvas');
		// Fit width 800 css px at DPR 3 would be 2400 px wide; the DPR cap makes it 1600.
		expect(canvas.width).toBe(1600);
		for (let i = 0; i < 6; i++) button('Zoom in').click();
		flushSync();
		await settle();
		expect(canvas.width * canvas.height).toBeLessThanOrEqual(PDF_MAX_PIXELS);
		expect(canvas.width * canvas.height).toBeGreaterThan(PDF_MAX_PIXELS * 0.9);
	});

	it('a page with no honest size shows "couldn\'t be drawn" and never sizes the canvas', async () => {
		pdf.state.pageSize = { width: 0, height: 792 };
		await open();
		expect(document.body.textContent).toContain("This page couldn't be drawn.");
		expect(pdf.state.renders).toHaveLength(0);
	});
});

describe('AttachmentPdfPreview — a failed page leaves no stale pixels (r5b-L1, L2)', () => {
	it('L1: a page with no honest size clears the previous page\'s canvas and box before the alert', async () => {
		await open();
		const canvas = q<HTMLCanvasElement>('canvas');
		expect(canvas.width).toBe(800);
		expect(canvas.style.width).toBe('800px');
		pdf.state.pageSize = { width: 0, height: 792 };
		button('Next page').click();
		flushSync();
		await settle();
		expect(document.body.textContent).toContain("This page couldn't be drawn.");
		expect(canvas.width).toBe(0);
		expect(canvas.height).toBe(0);
		expect(canvas.style.width).toBe('');
		expect(canvas.style.height).toBe('');
	});

	it('L2: opening new bytes resets the canvas box (the new document\'s canvas does not inherit the old size)', async () => {
		await open(pdfBytes(10));
		expect(q<HTMLCanvasElement>('canvas').style.width).toBe('800px');
		// The new document's first page never resolves, so nothing but the open effect can reset the box.
		pdf.state.getPage.set(1, never);
		props.bytes = pdfBytes(20);
		flushSync();
		await settle();
		expect(q<HTMLCanvasElement>('canvas').style.width).toBe('');
	});

	it("opening new bytes clears the old document's \"couldn't be drawn\" even when the new one never renders", async () => {
		pdf.state.pageSize = { width: 0, height: 792 };
		await open(pdfBytes(10));
		expect(document.body.textContent).toContain("This page couldn't be drawn.");
		// The new document's scroll region measures 0 wide, so the render effect
		// returns before its own reset: only the open effect can clear the alert.
		pdf.state.pageSize = { width: 612, height: 792 };
		Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 0 });
		props.bytes = pdfBytes(20);
		flushSync();
		await settle();
		expect(status()).toBe('Page 1 of 3');
		expect(document.body.textContent).not.toContain("This page couldn't be drawn.");
	});
});

describe('AttachmentPdfPreview — page time limit', () => {
	const alert = () => document.querySelector('[role="alert"]')?.textContent?.trim();
	const worker = (index: number) => pdf.state.tasks[index].params.worker as InstanceType<typeof pdf.PDFWorker>;
	const drawn = () => pdf.state.renders.map((r) => r.page);

	beforeEach(() => {
		vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
	});

	async function advance(ms: number) {
		await vi.advanceTimersByTimeAsync(ms);
		await settle();
	}

	async function click(label: string) {
		button(label).click();
		flushSync();
		await settle();
	}

	async function changeWidth(width: number) {
		const target = q('.attachment-pdf-scroll');
		Object.defineProperty(target, 'clientWidth', { configurable: true, value: width });
		resize([{ target }]);
		flushSync();
		await settle();
	}

	async function close() {
		await unmount(component!);
		component = undefined;
		await settle();
	}

	it.each(['render', 'getPage'] as const)('limits a stalled %s to 30 seconds and keeps the controls usable', async (stage) => {
		const bytes = pdfBytes();
		await open(bytes);
		const canvas = q<HTMLCanvasElement>('canvas');
		const input = q<HTMLInputElement>('.attachment-pdf-page-input');
		pdf.state[stage].set(1, never);
		await click('Zoom in');
		await advance(29_000);
		expect(alert()).toBeUndefined();
		expect(pdf.state.tasks).toHaveLength(1);
		await advance(1000);
		expect(alert()).toBe("This page couldn't be drawn.");
		expect(q('canvas')).toBe(canvas);
		expect([canvas.width, canvas.height, canvas.style.width, canvas.style.height]).toEqual([0, 0, '', '']);
		expect(q('.attachment-pdf-page-input')).toBe(input);
		expect(input.value).toBe('1');
		expect(status()).toBe('Page 1 of 3');
		expect(q('.attachment-pdf-zoom').textContent).toBe('125%');
		expect(pdf.state.tasks).toHaveLength(2);
		expect(pdf.state.tasks[0].destroyed).toBe(true);
		expect(worker(0).destroyed).toBe(true);
		expect(worker(1)).not.toBe(worker(0));
		expect(worker(1).destroyed).toBe(false);
		expect(bytes.byteLength).toBe(64);
		if (stage === 'render') expect(pdf.state.renders.at(-1)?.cancelled).toBe(true);
		expect(vi.getTimerCount()).toBe(0);
		await click('Next page');
		expect(alert()).toBeUndefined();
		expect(status()).toBe('Page 2 of 3');
		expect(drawn().at(-1)).toBe(2);
		expect(canvas.width).toBe(1000);
	});

	it.each(['extraction', 'textRender'] as const)('keeps a drawn page when %s fails, with no text layer and no alert', async (stage) => {
		const failure = Promise.withResolvers<void>();
		failure.promise.catch(() => {});
		failure.reject(new Error('text failed'));
		pdf.state[stage] = failure.promise;
		await open();
		await settle();
		expect(alert()).toBeUndefined();
		expect(q<HTMLCanvasElement>('canvas').width).toBeGreaterThan(0);
		expect(q('.textLayer').childNodes).toHaveLength(0);
		expect(pdf.state.cleanups).toBe(1);
		expect(pdf.state.tasks).toHaveLength(1);
		pdf.state[stage] = undefined;
		await click('Next page');
		expect(alert()).toBeUndefined();
		expect(q('.textLayer').textContent).toBe('Page 2');
	});

	it.each(['extraction', 'textRender'] as const)('includes stalled %s in the canvas deadline and skips the stuck page', async (stage) => {
		const canvas = Promise.withResolvers<void>();
		pdf.state.render.set(1, canvas.promise);
		pdf.state[stage] = never;
		await open();
		await advance(20_000);
		canvas.resolve();
		await settle();
		expect(pdf.state.textRequests).toHaveLength(1);
		if (stage === 'textRender') expect(q('.textLayer').textContent).toBe('Page 1');
		await advance(9_999);
		expect(alert()).toBeUndefined();
		await advance(1);
		expect(alert()).toBe("This page couldn't be drawn.");
		expect(q<HTMLCanvasElement>('canvas').width).toBe(0);
		expect(q('.textLayer').childNodes).toHaveLength(0);
		if (stage === 'textRender') expect(pdf.state.layers[0].canceled).toBe(true);
		expect(worker(0).destroyed).toBe(true);
		pdf.state[stage] = undefined;
		await changeWidth(700);
		await advance(60_000);
		expect(pdf.state.tasks).toHaveLength(2);
		expect(pdf.state.pages).toEqual([[1, 1]]);
		await click('Next page');
		expect(alert()).toBeUndefined();
		expect(pdf.state.pages).toEqual([[1, 1], [2, 2]]);
		expect(q('.textLayer').textContent).toBe('Page 2');
	});

	it.each(['getAnnotations', 'getDestination'] as const)('shares the canvas deadline with stalled %s and reopens once', async (stage) => {
		const text = Promise.withResolvers<void>();
		pdf.state.textRender = text.promise;
		if (stage === 'getDestination') pdf.state.getAnnotations.mockResolvedValueOnce([{ ...link, dest: 'end' }]);
		pdf.state[stage].mockReturnValueOnce(new Promise<never>(() => {}));
		await open();
		await advance(20_000);
		text.resolve();
		await advance(9_999);
		expect(pdf.state[stage]).toHaveBeenCalledTimes(1);
		expect(q('.textLayer').textContent).toBe('Page 1');
		expect(alert()).toBeUndefined();
		await advance(1);
		expect(alert()).toBe("This page couldn't be drawn.");
		expect(q<HTMLCanvasElement>('canvas').width).toBe(0);
		expect(q('.textLayer').childNodes).toHaveLength(0);
		expect(linkLayer().children).toHaveLength(0);
		expect(worker(0).destroyed).toBe(true);
		await advance(60_000);
		expect(pdf.state.tasks).toHaveLength(2);
		expect(drawn()).toEqual([1]);
		await click('Next page');
		expect(alert()).toBeUndefined();
		expect(drawn()).toEqual([1, 2]);
		expect(q('.textLayer').textContent).toBe('Page 2');
	});

	it('keeps the canvas and text when annotation extraction rejects', async () => {
		pdf.state.getAnnotations.mockRejectedValueOnce(new Error('annotations failed'));
		await open();
		expect(pdf.state.getAnnotations).toHaveBeenCalledOnce();
		expect(alert()).toBeUndefined();
		expect(q<HTMLCanvasElement>('canvas').width).toBeGreaterThan(0);
		expect(q('.textLayer').textContent).toBe('Page 1');
		expect(linkLayer().children).toHaveLength(0);
		expect(pdf.state.cleanups).toBe(1);
	});

	it('skips the stuck page on reopen and resize until zoom changes', async () => {
		pdf.state.render.set(1, never);
		await open();
		await advance(30_000);
		pdf.state.render.clear();
		await changeWidth(700);
		expect(pdf.state.pages).toEqual([[1, 1]]);
		expect(alert()).toBe("This page couldn't be drawn.");
		await click('Zoom in');
		expect(pdf.state.pages).toEqual([[1, 1], [2, 1]]);
		expect(q<HTMLCanvasElement>('canvas').width).toBe(875);
		expect(alert()).toBeUndefined();
	});

	it('times out once when a resize queues the same page during a stalled render', async () => {
		pdf.state.render.set(1, never);
		await open();
		await advance(20_000);
		await changeWidth(900);
		await advance(10_000);
		expect(alert()).toBe("This page couldn't be drawn.");
		await advance(60_000);
		expect(pdf.state.pages).toEqual([[1, 1]]);
		expect(pdf.state.tasks).toHaveLength(2);
		expect(vi.getTimerCount()).toBe(0);
	});

	it('draws a queued page only on the new document without flashing an alert and allows a return', async () => {
		pdf.state.getPage.set(1, never);
		await open();
		const alerts: Element[] = [];
		const observer = new MutationObserver((records) => {
			for (const record of records) for (const node of record.addedNodes) {
				if (node instanceof Element && node.matches('[role="alert"]')) alerts.push(node);
			}
		});
		observer.observe(document.body, { childList: true, subtree: true });
		await click('Next page');
		await advance(30_000);
		observer.disconnect();
		expect(pdf.state.pages).toEqual([[1, 1], [2, 2]]);
		expect(drawn()).toEqual([2]);
		expect(alerts).toEqual([]);
		pdf.state.getPage.clear();
		await click('Previous page');
		expect(drawn()).toEqual([2, 1]);
	});

	it('accepts a page change while the replacement document is opening', async () => {
		pdf.state.render.set(1, never);
		await open();
		const pending = Promise.withResolvers<void>();
		pdf.state.open = pending.promise;
		await advance(30_000);
		await click('Next page');
		expect(status()).toBe('Page 2 of 3');
		expect(alert()).toBeUndefined();
		expect(drawn()).toEqual([1]);
		pending.resolve();
		await settle();
		expect(drawn()).toEqual([1, 2]);
	});

	it('shares one deadline between getPage and render', async () => {
		const pending = Promise.withResolvers<void>();
		pdf.state.getPage.set(1, pending.promise);
		pdf.state.render.set(1, never);
		await open();
		await advance(20_000);
		pending.resolve();
		await settle();
		expect(drawn()).toEqual([1]);
		await advance(10_000);
		expect(alert()).toBe("This page couldn't be drawn.");
	});

	describe('while the tab is hidden', () => {
		let visibility: DocumentVisibilityState;
		let listeners: Set<unknown>;

		beforeEach(() => {
			visibility = 'visible';
			listeners = new Set();
			vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility);
			const add = document.addEventListener.bind(document);
			const remove = document.removeEventListener.bind(document);
			vi.spyOn(document, 'addEventListener').mockImplementation((type: string, fn: any, o?: any) => {
				if (type === 'visibilitychange') listeners.add(fn);
				add(type, fn, o);
			});
			vi.spyOn(document, 'removeEventListener').mockImplementation((type: string, fn: any, o?: any) => {
				if (type === 'visibilitychange') listeners.delete(fn);
				remove(type, fn, o);
			});
		});
		afterEach(() => vi.restoreAllMocks());

		async function show(state: DocumentVisibilityState) {
			visibility = state;
			document.dispatchEvent(new Event('visibilitychange'));
			await settle();
		}

		// pdf.js draws on requestAnimationFrame, which a hidden tab pauses: the
		// pending render stands for that pause.
		it.each(['during the draw', 'before the page starts'])('does not count hidden time when hidden %s, and the page draws on return', async (when) => {
			const paused = Promise.withResolvers<void>();
			pdf.state.render.set(1, paused.promise);
			if (when === 'before the page starts') visibility = 'hidden';
			await open();
			if (when === 'during the draw') {
				await advance(20_000);
				await show('hidden');
			}
			expect(vi.getTimerCount()).toBe(0);
			await advance(120_000);
			expect(alert()).toBeUndefined();
			expect(pdf.state.tasks).toHaveLength(1);
			await show('visible');
			expect(vi.getTimerCount()).toBe(1);
			paused.resolve();
			await settle();
			expect(drawn()).toEqual([1]);
			expect(pdf.state.renders[0].cancelled).toBe(false);
			expect(q<HTMLCanvasElement>('canvas').width).toBe(800);
			expect(alert()).toBeUndefined();
			expect(pdf.state.tasks).toHaveLength(1);
			expect(vi.getTimerCount()).toBe(0);
			expect(listeners.size).toBe(0);
		});

		it('pauses the deadline during hidden text extraction and finishes on return', async () => {
			const pending = Promise.withResolvers<void>();
			pdf.state.extraction = pending.promise;
			await open();
			expect(pdf.state.textRequests).toHaveLength(1);
			await show('hidden');
			await advance(120_000);
			await show('visible');
			pending.resolve();
			await settle();
			expect(alert()).toBeUndefined();
			expect(pdf.state.tasks).toHaveLength(1);
			expect(q('.textLayer').textContent).toBe('Page 1');
			expect(vi.getTimerCount()).toBe(0);
			expect(listeners.size).toBe(0);
		});

		it('cancels the run on unmount during extraction and ignores late text', async () => {
			const pending = Promise.withResolvers<void>();
			pdf.state.extraction = pending.promise;
			await open();
			expect(pdf.state.textRequests).toHaveLength(1);
			await close();
			expect(pdf.state.renders[0].cancelled).toBe(true);
			expect(vi.getTimerCount()).toBe(0);
			expect(listeners.size).toBe(0);
			pending.resolve();
			await settle();
			expect(pdf.state.layers).toHaveLength(0);
		});

		it('removes the timer and listener on unmount during annotation extraction', async () => {
			const pending = Promise.withResolvers<unknown[]>();
			pdf.state.getAnnotations.mockReturnValueOnce(pending.promise);
			await open();
			expect(pdf.state.getAnnotations).toHaveBeenCalledOnce();
			expect(listeners.size).toBe(1);
			await close();
			expect(listeners.size).toBe(0);
			expect(vi.getTimerCount()).toBe(0);
			pending.resolve([{ ...link, dest: 'late' }]);
			await settle();
			expect(pdf.state.getDestination).not.toHaveBeenCalled();
		});

		it('gives a stuck page a fresh 30 seconds on return, then times out once', async () => {
			pdf.state.render.set(1, never);
			await open();
			await advance(29_000);
			await show('hidden');
			await advance(60_000);
			await show('visible');
			// A second event without a hide restarts the limit rather than adding one.
			await show('visible');
			expect(vi.getTimerCount()).toBe(1);
			await advance(29_999);
			expect(alert()).toBeUndefined();
			await advance(1);
			expect(alert()).toBe("This page couldn't be drawn.");
			expect(pdf.state.tasks).toHaveLength(2);
			expect(listeners.size).toBe(0);
			await show('hidden');
			await show('visible');
			expect(vi.getTimerCount()).toBe(0);
		});

		it.each(['visible', 'hidden'] as const)('leaves no timer or listener after an unmount while %s', async (state) => {
			pdf.state.render.set(1, never);
			await open();
			expect(listeners.size).toBe(1);
			await show(state);
			await close();
			expect(listeners.size).toBe(0);
			expect(vi.getTimerCount()).toBe(0);
		});
	});

	it('destroys an initializing worker if unmounted before getDocument', async () => {
		const pending = Promise.withResolvers<void>();
		pdf.state.ready = pending.promise;
		await open();
		await close();
		expect(pdf.state.workers).toHaveLength(1);
		expect(pdf.state.workers[0].destroyed).toBe(true);
		pending.resolve();
		await settle();
		expect(pdf.state.tasks).toHaveLength(0);
		expect(vi.getTimerCount()).toBe(0);
	});

	it('starts the next deadline after the previous page releases the queue', async () => {
		const pending = Promise.withResolvers<void>();
		pdf.state.getPage.set(1, pending.promise);
		pdf.state.render.set(2, never);
		await open();
		await click('Next page');
		await advance(20_000);
		expect(drawn()).toEqual([]);
		pending.resolve();
		await settle();
		expect(drawn()).toEqual([2]);
		await advance(29_999);
		expect(alert()).toBeUndefined();
		await advance(1);
		expect(alert()).toBe("This page couldn't be drawn.");
		expect(status()).toBe('Page 2 of 3');
	});

	it.each(['getPage', 'render'] as const)('ignores a late %s result after a timeout', async (stage) => {
		const late = Promise.withResolvers<void>();
		pdf.state[stage].set(1, late.promise);
		await open();
		await advance(30_000);
		await click('Next page');
		const canvas = q<HTMLCanvasElement>('canvas');
		const width = canvas.width;
		pdf.state.pageSize = { width: 0, height: 0 };
		if (stage === 'getPage') late.resolve();
		else late.reject(new Error('late render failure'));
		await settle();
		expect(drawn()).toEqual(stage === 'getPage' ? [2] : [1, 2]);
		expect(width).toBe(800);
		expect(canvas.width).toBe(width);
		expect(canvas.style.width).toBe('800px');
		expect(alert()).toBeUndefined();
	});

	it.each(['timeout', 'unmount'])('terminates the worker after a 1 second grace on %s when destroy stalls', async (reason) => {
		pdf.state.render.set(1, never);
		pdf.state.destroy.set(1, never);
		await open();
		if (reason === 'timeout') await advance(30_000);
		else await close();
		expect(pdf.state.tasks[0].destroyed).toBe(true);
		expect(vi.getTimerCount()).toBe(1);
		await advance(999);
		expect(worker(0).destroyed).toBe(false);
		await advance(1);
		expect(worker(0).destroyed).toBe(true);
		expect(vi.getTimerCount()).toBe(0);
	});

	it.each(['resolve', 'reject'] as const)('clears the grace timer as soon as destroy settles by %s', async (outcome) => {
		const pending = Promise.withResolvers<void>();
		pdf.state.destroy.set(2, pending.promise);
		await open();
		await click('Next page');
		expect(vi.getTimerCount()).toBe(0);
		await close();
		expect(vi.getTimerCount()).toBe(1);
		pending[outcome]();
		await settle();
		expect(worker(0).destroyed).toBe(true);
		expect(vi.getTimerCount()).toBe(0);
	});

	it('cleans up a normal page change and unmount without leaving a timer', async () => {
		await open();
		await click('Next page');
		expect(vi.getTimerCount()).toBe(0);
		await close();
		expect(worker(0).destroyed).toBe(true);
		expect(vi.getTimerCount()).toBe(0);
	});

	it.each(['stalled render', 'pending reopen'])('resets immediately for new bytes during a %s', async (stage) => {
		await open();
		await click('Zoom in');
		pdf.state.render.set(2, never);
		await click('Next page');
		const pending = Promise.withResolvers<void>();
		if (stage === 'pending reopen') {
			pdf.state.open = pending.promise;
			await advance(30_000);
			expect(pdf.state.tasks).toHaveLength(2);
		}
		pdf.state.open = undefined;
		pdf.state.numPages = 4;
		props.bytes = pdfBytes(80);
		flushSync();
		await settle();
		expect(status()).toBe('Page 1 of 4');
		expect(q<HTMLInputElement>('.attachment-pdf-page-input').value).toBe('1');
		expect(q('.attachment-pdf-zoom').textContent).toBe('100%');
		expect(drawn().at(-1)).toBe(1);
		expect(alert()).toBeUndefined();
		expect(vi.getTimerCount()).toBe(0);
		pending.resolve();
		await settle();
		expect(status()).toBe('Page 1 of 4');
		expect(drawn()).toEqual([1, 1, 2, 1]);
	});

	it('shows the document error if the reopen fails', async () => {
		pdf.state.render.set(1, never);
		await open();
		pdf.state.fail = { name: 'InvalidPDFException' };
		await advance(30_000);
		expect(alert()).toContain("This PDF couldn't be displayed.");
		expect(worker(1).destroyed).toBe(true);
		expect(vi.getTimerCount()).toBe(0);
	});
});

describe('AttachmentPdfPreview — lifecycle (U4)', () => {
	it('destroys the loading task on unmount', async () => {
		await open();
		expect(pdf.state.tasks[0].destroyed).toBe(false);
		await unmount(component!);
		component = undefined;
		expect(pdf.state.tasks[0].destroyed).toBe(true);
	});

	it('destroys the previous document when the bytes change and opens the new one', async () => {
		await open(pdfBytes(10));
		props.bytes = pdfBytes(20);
		flushSync();
		await settle();
		expect(pdf.state.tasks).toHaveLength(2);
		expect(pdf.state.tasks[0].destroyed).toBe(true);
		expect(pdf.state.tasks[1].destroyed).toBe(false);
		expect(status()).toBe('Page 1 of 3');
	});

	it('shows a terminal message for a password-protected PDF and another for a corrupt one', async () => {
		pdf.state.fail = { name: 'PasswordException' };
		await open();
		expect(document.body.textContent).toContain('password-protected');
		expect(document.querySelector('canvas')).toBeNull();
		await unmount(component!);
		component = undefined;
		document.body.replaceChildren();
		pdf.state.fail = { name: 'InvalidPDFException' };
		await open();
		expect(document.body.textContent).toContain("couldn't be displayed");
	});
});

describe('AttachmentPdfPreview — canvas and text (U5)', () => {
	it('renders no anchors, frames, embeds or objects on a page without annotations', async () => {
		await open();
		for (const tag of ['a', 'iframe', 'embed', 'object', 'img', 'svg', 'form', 'script']) {
			expect(document.querySelector(tag), tag).toBeNull();
		}
		expect(document.querySelectorAll('canvas')).toHaveLength(1);
	});

	// The component's own source, as TASK-4074's sanitizer proof does for its
	// pipeline: the layers and sinks this slice excludes must not even be named.
	it.each([
		['AnnotationLayer', /AnnotationLayer/],
		['unsafeUrl', /unsafeUrl/],
		['marked content', /includeMarkedContent\s*:\s*true/],
		['innerHTML', /innerHTML/],
		['outerHTML', /outerHTML/],
		['insertAdjacentHTML', /insertAdjacentHTML/],
		['DOMParser', /DOMParser/],
		['docBaseUrl', /docBaseUrl/],
		['PDFViewer / EventBus', /PDFViewer|EventBus/],
		['{@html}', /\{@html/],
		['an <a> element', /<a[\s>]/],
		['<iframe>', /<iframe/i],
		['<embed>', /<embed/i],
		['<object>', /<object/i],
		['enableScripting', /enableScripting/],
		['the pdf.js sandbox / quickjs', /pdf\.sandbox|quickjs/i],
		['a blob: URL', /blob:|createObjectURL/],
		['a url: parameter to getDocument', /getDocument\(\{[^}]*\burl\s*:/s],
		['an eval', /\beval\s*\(|new Function/]
	])('the source never uses %s', (_name, re) => {
		// Strip comments: the header documents what is excluded, by name.
		const code = source.replace(/<!--[\s\S]*?-->/g, '').replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
		expect(code).not.toMatch(re);
	});

	it.each([
		['PdfLinkLayer.svelte', layerSource],
		['pdfLinks.ts', policySource]
	])('%s only handles link data and uses no HTML or navigation APIs', (_, code) => {
		for (const forbidden of [
			/unsafeUrl/, /innerHTML/, /outerHTML/, /insertAdjacentHTML/, /DOMParser/, /\{@html/,
			/AnnotationLayer/, /enableScripting/, /\battachment\b(?!-pdf-links)/, /\bactions\b/, /setOCGState/,
			/window\s*\.\s*open/, /location\s*\.\s*href\s*=/, /location\s*\.\s*assign/
		]) expect(code).not.toMatch(forbidden);
	});
});
