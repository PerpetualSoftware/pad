import { describe, it, expect } from 'vitest';
import { getSurfaceRenderer } from './surfaceRenderers';

// The single decision of WHICH renderer draws an attachment (TASK-2476). Each id
// is defined AS a predicate's allowlist — 'raster-image' as DR-16's, 'text' as
// canPreviewAsText's (IDEA-2712) — so this pins that it fails closed on
// everything else: the invariant the viewer's no-bytes fallback rests on.
describe('getSurfaceRenderer', () => {
	it("returns 'raster-image' for every DR-16 raster type", () => {
		for (const mime of [
			'image/png',
			'image/jpeg',
			'image/gif',
			'image/webp',
			'image/avif',
		]) {
			expect(getSurfaceRenderer(mime)).toBe('raster-image');
		}
	});

	it('returns null for an unsafe / active type (SVG), which becomes the fallback', () => {
		// image/svg+xml carries active content — the exact hole the allowlist closes.
		expect(getSurfaceRenderer('image/svg+xml')).toBeNull();
	});

	it("returns 'text' for the in-app text-preview allowlist", () => {
		// IDEA-2712 / GitHub #1169. text/plain moved from the null arm to here —
		// a deliberate contract change, not a widened raster set: it is the
		// in-app renderer claiming it, and canBrowserPreview is untouched.
		for (const mime of ['text/markdown', 'text/plain', 'application/json', 'application/yaml', 'application/toml']) {
			expect(getSurfaceRenderer(mime)).toBe('text');
		}
	});

	it('returns null for types no renderer claims', () => {
		for (const mime of ['application/zip', 'image/tiff']) {
			expect(getSurfaceRenderer(mime)).toBeNull();
		}
	});

	it('fails closed on the force-download bucket, which is CategoryText server-side', () => {
		// PLAN-2393 DR-6: these would XSS if inlined. They share a server-side
		// CATEGORY with markdown, which is exactly why the predicate behind
		// 'text' is a MIME allowlist and never a category test — a category
		// selector would admit all three of these.
		//
		// HONEST ABOUT WHAT THIS IS: it passes against origin/main
		// too, where EVERYTHING non-raster returned null. It is a REGRESSION
		// GUARD against a future widening — the one that would follow from
		// reaching for `CategoryText` — not evidence that this branch's change
		// works. The discriminating tests for that are the `'text'` cases above.
		for (const mime of ['text/html', 'text/javascript', 'application/javascript']) {
			expect(getSurfaceRenderer(mime)).toBeNull();
		}
	});

	it("returns 'table' for exactly the CSV and TSV allowlist", () => {
		for (const mime of ['text/csv', 'text/tab-separated-values']) {
			expect(getSurfaceRenderer(mime)).toBe('table');
		}
	});

	it("returns 'pdf' for exactly application/pdf (TASK-4075), parameters and case ignored", () => {
		for (const mime of ['application/pdf', 'Application/PDF', 'application/pdf; charset=binary']) {
			expect(getSurfaceRenderer(mime)).toBe('pdf');
		}
	});

	// MIME-exact: never by prefix, category, spelling variant or extension. The
	// octet-stream row is the extension case: a `.pdf` NAME cannot reach this
	// function at all, which is the point.
	it.each(['application/x-pdf', 'text/pdf', 'application/pdf-x', 'application/pdfa',
		'application/octet-stream', 'application/postscript', 'image/vnd.adobe.photoshop', null])(
		'%s does not claim the pdf renderer',
		(mime) => expect(getSurfaceRenderer(mime)).toBeNull()
	);

	it.each(['text/xml', 'application/xhtml+xml', 'text/html', 'text/javascript',
		'image/svg+xml', 'application/xml', 'text/yaml', 'text/unknown', null])(
		'privacy boundary: %s claims no renderer even though text categories might admit it',
		(mime) => expect(getSurfaceRenderer(mime)).toBeNull()
	);

	it("returns 'sheet' for exactly XLSX and ODS (TASK-4076), parameters and case ignored", () => {
		for (const mime of [
			'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
			'application/vnd.oasis.opendocument.spreadsheet',
			'Application/VND.oasis.opendocument.spreadsheet; charset=binary'
		]) {
			expect(getSurfaceRenderer(mime)).toBe('sheet');
		}
	});

	// Legacy .xls is the download fallback (TASK-5097); a category or family test
	// would claim it, and every other office document with it.
	it.each(['application/vnd.ms-excel', 'application/vnd.ms-excel.sheet.macroEnabled.12',
		'application/vnd.ms-excel.sheet.binary.macroEnabled.12', 'application/msword',
		'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
		'application/vnd.oasis.opendocument.text', 'application/zip', 'application/octet-stream', null])(
		'%s does not claim the sheet renderer',
		(mime) => expect(getSurfaceRenderer(mime)).toBeNull()
	);

	// TASK-5336: exactly the audio and video types the server serves inline.
	it.each(['video/mp4', 'video/webm', 'video/quicktime', 'Video/MP4', ' video/webm; codecs="vp8"'])(
		"%s claims the 'video' renderer",
		(mime) => expect(getSurfaceRenderer(mime)).toBe('video')
	);
	it.each(['audio/mpeg', 'audio/wav', 'audio/ogg', 'audio/webm', 'audio/flac', 'audio/aac', 'audio/mp4',
		'AUDIO/WAV', 'audio/ogg; codecs=opus'])(
		"%s claims the 'audio' renderer",
		(mime) => expect(getSurfaceRenderer(mime)).toBe('audio')
	);
	it.each(['video/x-matroska', 'video/x-msvideo', 'video/ogg', 'video/mp4x', 'audio/x-aiff', 'audio/wave',
		'audio/x-wav', 'audio/', 'video/', 'application/ogg', 'application/octet-stream', '', null])(
		'%s claims no media renderer',
		(mime) => expect(getSurfaceRenderer(mime)).toBeNull()
	);

	it('fails closed on an unresolved (null) MIME', () => {
		expect(getSurfaceRenderer(null)).toBeNull();
	});
});
