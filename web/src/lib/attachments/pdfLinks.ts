import { safeLinkHref } from '#lib/chat/urlPolicy.ts';

export const PDF_MAX_LINKS = 1000;
export const PDF_MAX_LINK_URL = 4096;
export const PDF_MAX_LINK_AREA = 0.9;
/** Entries examined per page, honored or not: the scan runs on the main thread and no deadline can interrupt it. */
export const PDF_MAX_ANNOTATIONS = 10_000;

type Viewport = {
	width: number;
	height: number;
	convertToViewportPoint(x: number, y: number): number[];
};

type Destinations = {
	numPages: number;
	getDestination(id: string): Promise<unknown[] | null>;
	getPageIndex(ref: unknown): Promise<number>;
};

type Box = { left: number; top: number; width: number; height: number };
export type PdfNav = 'next' | 'prev' | 'first' | 'last';
export type PdfLink =
	| { box: Box; kind: 'external'; href: string }
	| { box: Box; kind: 'page'; page: number }
	| { box: Box; kind: 'nav'; action: PdfNav };

export function externalHref(url: unknown, origin: string): string | null {
	if (typeof url !== 'string' || url.length > PDF_MAX_LINK_URL || !/^https?:\/\//i.test(url)) return null;
	const safe = safeLinkHref(url, origin);
	if (safe === null) return null;
	try {
		return new URL(safe, origin).href;
	} catch {
		return null;
	}
}

/** Transform both corners before clipping so rotated pages use the same box as the canvas. */
export function linkBox(rect: unknown, viewport: Viewport): Box | null {
	if (!Array.isArray(rect) || rect.length !== 4) return null;
	const [x1, y1, x2, y2] = rect;
	const { width, height } = viewport;
	if (![x1, y1, x2, y2, width, height].every(Number.isFinite) || width <= 0 || height <= 0) return null;

	const [ax, ay] = viewport.convertToViewportPoint(x1, y1);
	const [bx, by] = viewport.convertToViewportPoint(x2, y2);
	if (![ax, ay, bx, by].every(Number.isFinite)) return null;
	const left = Math.max(0, Math.min(ax, bx));
	const top = Math.max(0, Math.min(ay, by));
	const w = (Math.min(width, Math.max(ax, bx)) - left) / width;
	const h = (Math.min(height, Math.max(ay, by)) - top) / height;
	if (w <= 0 || h <= 0 || w * h >= PDF_MAX_LINK_AREA) return null;
	return { left: left / width * 100, top: top / height * 100, width: w * 100, height: h * 100 };
}

export async function resolveDestPage(
	dest: unknown, doc: Destinations, isCanceled: () => boolean = () => false
): Promise<number | null> {
	try {
		if (typeof dest === 'string') {
			dest = await doc.getDestination(dest);
			if (isCanceled()) return null;
		}
		if (!Array.isArray(dest)) return null;
		let index: unknown = dest[0];
		if (index && typeof index === 'object' && !Array.isArray(index)) {
			const { num, gen } = index as Record<string, unknown>;
			if (typeof num !== 'number' || !Number.isInteger(num) || num < 0 ||
				typeof gen !== 'number' || !Number.isInteger(gen) || gen < 0) return null;
			index = await doc.getPageIndex(index);
			if (isCanceled()) return null;
		}
		return typeof index === 'number' && Number.isInteger(index) && index >= 0 && index < doc.numPages
			? index + 1 : null;
	} catch {
		// A broken reference affects only this destination.
		return null;
	}
}

function navigation(action: unknown): PdfNav | null {
	switch (action) {
		case 'NextPage': return 'next';
		case 'PrevPage': return 'prev';
		case 'FirstPage': return 'first';
		case 'LastPage': return 'last';
		default: return null;
	}
}

export async function buildPdfLinks(
	annotations: unknown, viewport: Viewport, doc: Destinations, isCanceled: () => boolean
): Promise<PdfLink[]> {
	if (!Array.isArray(annotations)) return [];
	const links: PdfLink[] = [];
	for (const entry of annotations.slice(0, PDF_MAX_ANNOTATIONS)) {
		if (isCanceled()) return [];
		if (!entry || typeof entry !== 'object') continue;
		const data = entry as Record<string, unknown>;
		if (data.annotationType !== 2 || data.subtype !== 'Link') continue;
		const box = linkBox(data.rect, viewport);
		if (!box) continue;

		const href = externalHref(data.url, location.origin);
		if (href !== null) {
			links.push({ box, kind: 'external', href });
		} else if (data.dest != null) {
			const page = await resolveDestPage(data.dest, doc, isCanceled);
			if (isCanceled()) return [];
			if (page !== null) links.push({ box, kind: 'page', page });
		} else {
			const action = navigation(data.action);
			if (action) links.push({ box, kind: 'nav', action });
		}
		if (links.length === PDF_MAX_LINKS) break;
	}
	return links;
}
