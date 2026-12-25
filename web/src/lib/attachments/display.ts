/**
 * Display helpers shared by every attachment surface (TASK-2383, TASK-2417).
 *
 * These were private to `#lib/components/settings/StorageTab.svelte` until the
 * item attachment strip needed the same mime table; extracted here so there is
 * exactly one icon mapping and one byte formatter to maintain.
 *
 * TASK-2417 (PLAN-2392 DR-3) folded the editor chip's two private icon helpers
 * into `iconForAttachment` below, so the live attachment surfaces — strip,
 * StorageTab, editor chip — now share one mapper. (The static markdown
 * renderer's byte formatter and CopyItemDialog's are deliberately out of
 * scope; this is "three live helpers become one", not "one formatter exists in
 * the repo".)
 */

import familyFixture from './mime-families.json';
import { ownValue } from '#lib/utils/ownValue.ts';
import { GENERIC_ICON_ID, isAttachmentIconId, type AttachmentIconId } from './icons/index';

// Same algorithm as web/src/routes/(console)/settings/billing/+page.svelte. Picks a
// unit so the displayed value is < 1024; bump thresholds nudged down half
// the previous unit so 1,048,575 bytes reads as "1.0 MB" rather than the
// misleading "1024 KB" you'd get from a straight Math.round at the KB tier.
//
// Note this renders `0 B` for a zero byte count and does not special-case
// non-finite input — deliberately (DR-3b). A surface that would rather show
// nothing than "0 B" (the editor chip) keeps that conditional at its own call
// site; the helper does not grow a mode.
/**
 * A filename safe to put in a sentence.
 *
 * `filename` is nominally always present, but a row can carry an empty one —
 * an upload with no name, a legacy row — and every surface then renders the
 * gap differently: a blank tile, an accessible name that says nothing, and a
 * confirmation reading "Delete ?", which is the one place it actually matters
 * because the user is being asked to approve something unnamed.
 *
 * Deliberately generic rather than clever: the id is not a name, and inventing
 * one from the MIME would claim knowledge the row does not have.
 */
export function displayFilename(filename: string | null | undefined): string {
	const trimmed = (filename ?? '').trim();
	return trimmed || 'Untitled file';
}

/**
 * Wrap text in a first-strong isolate (U+2068 .. U+2069) so a file name with
 * bidi controls (a right-to-left override, say) cannot reorder the text around
 * it. For attribute and plain-text strings (title, aria-label, toasts), where
 * `<bdi>` markup cannot go. Display only: never use it for `download=`, node
 * attrs, data attributes or any value that is stored or parsed back.
 */
export function isolateText(s: string): string {
	return '\u2068' + s + '\u2069';
}

/** `displayFilename`, isolated for a sentence, attribute or toast. */
export function displayFilenameIsolated(filename: string | null | undefined): string {
	return isolateText(displayFilename(filename));
}

export function formatBytes(bytes: number): string {
	if (bytes < 0) return `${bytes} B`;
	const KB = 1024;
	const MB = KB * 1024;
	const GB = MB * 1024;
	const bumpGB = GB - MB / 2;
	const bumpMB = MB - KB / 2;
	if (bytes >= bumpGB) return formatUnit(bytes / GB, 'GB');
	if (bytes >= bumpMB) return formatUnit(bytes / MB, 'MB');
	if (bytes >= KB) return formatUnit(bytes / KB, 'KB');
	return `${bytes} B`;
}

function formatUnit(value: number, unit: string): string {
	if (value >= 10) return `${Math.round(value)} ${unit}`;
	return `${value.toFixed(1)} ${unit}`;
}

/**
 * MIME → icon family, from the shared fixture. A Go test asserts the server's
 * upload allowlist is fully covered by that file (PLAN-2392 DR-3a), so the two
 * lists cannot drift apart silently.
 */
const MIME_FAMILIES: Record<string, string> = familyFixture.mime;

/**
 * Extension → icon family for the fallback path. The editor chip renders
 * before its HEAD probe returns a MIME, and a stored MIME can be a generic
 * `application/octet-stream`, so the filename is a real second source rather
 * than a theoretical one. Deliberately broader than the allowlist: an
 * extension costs nothing to recognize even for a format we would refuse as an
 * upload.
 */
const EXTENSION_FAMILIES: Record<string, AttachmentIconId> = {
	png: 'image',
	jpg: 'image',
	jpeg: 'image',
	gif: 'image',
	webp: 'image',
	avif: 'image',
	heic: 'image',
	heif: 'image',
	bmp: 'image',
	tif: 'image',
	tiff: 'image',
	svg: 'image',
	mp4: 'video',
	webm: 'video',
	mov: 'video',
	mkv: 'video',
	avi: 'video',
	mp3: 'audio',
	wav: 'audio',
	ogg: 'audio',
	flac: 'audio',
	aac: 'audio',
	m4a: 'audio',
	pdf: 'pdf',
	doc: 'document',
	docx: 'document',
	odt: 'document',
	rtf: 'document',
	xls: 'spreadsheet',
	xlsx: 'spreadsheet',
	ods: 'spreadsheet',
	csv: 'spreadsheet',
	tsv: 'spreadsheet',
	ppt: 'presentation',
	pptx: 'presentation',
	odp: 'presentation',
	zip: 'archive',
	tar: 'archive',
	gz: 'archive',
	tgz: 'archive',
	bz2: 'archive',
	'7z': 'archive',
	rar: 'archive',
	txt: 'text',
	md: 'text',
	json: 'text',
	xml: 'text',
	yaml: 'text',
	yml: 'text',
	toml: 'text',
	html: 'text',
	js: 'text',
	ts: 'text',
	css: 'text',
	sh: 'text',
	go: 'text',
	py: 'text',
};

/**
 * Pattern → family, checked after an exact fixture hit and the media-type
 * prefixes. Order matters: the specific `…ml` / `opendocument.*` markers come
 * first, so `application/vnd.ms-excel.sheet.macroEnabled.12` lands on
 * spreadsheet rather than on a broader match.
 *
 * The archive patterns are token-delimited on purpose. A bare `includes('zip')`
 * claims `application/vnd.airzip.filesecure.azf`, which is an encrypted
 * FileSECURE document and not an archive at all.
 */
const MIME_PATTERNS: ReadonlyArray<readonly [RegExp, AttachmentIconId]> = [
	[/wordprocessingml/, 'document'],
	[/spreadsheetml/, 'spreadsheet'],
	[/presentationml/, 'presentation'],
	[/opendocument\.text/, 'document'],
	[/opendocument\.spreadsheet/, 'spreadsheet'],
	[/opendocument\.presentation/, 'presentation'],
	[/(^|[.\-+/])ms-?excel([.\-+]|$)/, 'spreadsheet'],
	[/(^|[.\-+/])ms-?powerpoint([.\-+]|$)/, 'presentation'],
	[/(^|[.\-+/])ms-?word([.\-+]|$)/, 'document'],
	[/(^|[.\-+/])compressed([.\-+]|$)/, 'archive'],
	[/(^|[.\-+/])g?zip([.\-+]|$)/, 'archive'],
	[/(^|[.\-+/])rar([.\-+]|$)/, 'archive'],
	[/(^|[.\-+/])x-tar([.\-+]|$)/, 'archive'],
	// Generic office tier, last so the specific rules above win. These are the
	// three prefixes the deleted `categoryIcon` treated as "a document": every
	// vendor office format it didn't recognize more precisely (vnd.ms-project,
	// opendocument.graphics, …) landed on the document glyph rather than the
	// unknown one, and that is still the better answer than generic.
	[/^application\/vnd\.openxmlformats/, 'document'],
	[/^application\/vnd\.oasis/, 'document'],
	[/^application\/vnd\.ms-/, 'document'],
];

/** Strip parameters and case, matching the server's `NormalizeMIME`. */
function normalizeMime(mime: string | null | undefined): string {
	if (!mime) return '';
	const semi = mime.indexOf(';');
	return (semi >= 0 ? mime.slice(0, semi) : mime).trim().toLowerCase();
}

function extensionOf(filename: string | null | undefined): string {
	if (!filename) return '';
	return filename.toLowerCase().match(/\.([a-z0-9]+)$/)?.[1] ?? '';
}

/**
 * Pick the file-type icon for an attachment: MIME first, filename extension
 * second, generic file last. Returns an icon *identifier* — resolve it with
 * `AttachmentIcon.svelte` or `iconSvg()` from `./icons`.
 *
 * Renamed from `categoryIcon` in TASK-2417 (PLAN-2392 DR-3): it no longer
 * returns an emoji, it takes the filename as a second source, and it
 * deliberately does NOT correspond to the server's `Category` enum — that
 * bucketing drives storage quotas and is too coarse to tell a spreadsheet from
 * a slide deck.
 *
 * There is no "unknown" result: an unrecognized format gets the generic file
 * icon, never a question mark (DR-3a). The upload allowlist accepts formats
 * the extension table can't be relied on to catch — a valid upload may have no
 * extension at all — so a calm default is the only honest fallback.
 */
export function iconForAttachment(
	mime: string | null | undefined,
	filename?: string | null,
): AttachmentIconId {
	const m = normalizeMime(mime);

	const mapped = MIME_FAMILIES[m];
	if (mapped && isAttachmentIconId(mapped)) return mapped;

	// Type-prefix fallback for media the allowlist doesn't enumerate — a
	// future `image/jxl` should still read as a picture.
	if (m.startsWith('image/')) return 'image';
	if (m.startsWith('video/')) return 'video';
	if (m.startsWith('audio/')) return 'audio';

	// Pattern fallback for office/archive families the allowlist doesn't
	// enumerate. The helpers this replaced matched these by pattern, and rows
	// predating the current allowlist can still carry them (`x-rar-compressed`
	// was in the old `categoryIcon`), so dropping to the generic icon here
	// would be a visible regression on existing data rather than a
	// simplification.
	for (const [pattern, family] of MIME_PATTERNS) {
		if (pattern.test(m)) return family;
	}

	// A filename's extension is user-chosen: own keys only (BUG-3054).
	const byExtension = ownValue(EXTENSION_FAMILIES, extensionOf(filename));
	if (byExtension) return byExtension;

	// Last, and after the extension check: `text/*` is the widest of the
	// prefixes, so an unlisted text MIME (`text/x-comma-separated-values`)
	// should not out-vote a filename that says exactly what the file is. An
	// EXACT MIME hit above still wins over the extension — a mislabelled
	// filename shouldn't override a known type.
	if (m.startsWith('text/')) return 'text';

	return GENERIC_ICON_ID;
}

export function isImage(mime: string): boolean {
	return mime.startsWith('image/');
}

/** Human label per icon family, for the "what IS this file" line. */
const FAMILY_LABELS: Record<AttachmentIconId, string> = {
	image: 'Image',
	video: 'Video',
	audio: 'Audio',
	document: 'Document',
	spreadsheet: 'Spreadsheet',
	presentation: 'Presentation',
	pdf: 'PDF',
	archive: 'Archive',
	text: 'Text',
	generic: 'File',
};

/**
 * A short, human file-type description — "PDF", "PNG image", "XLSX
 * spreadsheet", "File" (PLAN-2392 DR-2 / DR-18).
 *
 * Built on `iconForAttachment` on purpose: the icon and the words beside it
 * must never disagree about what a file is, and reading the family from the
 * same mapper is the only way to guarantee that. The raw MIME is deliberately
 * NOT what surfaces show — `application/vnd.openxmlformats-officedocument.
 * spreadsheetml.sheet` is not a type a human reads — but it stays available
 * to call sites for a `title`.
 *
 * The extension is dropped when it merely repeats the family ("PDF · PDF")
 * and kept when it adds the specific format ("PNG image"). With neither a
 * usable MIME nor an extension the answer is the family fallback, "File" —
 * never an empty string, so the line never renders as a stray separator.
 */
export function describeAttachmentType(
	mime: string | null | undefined,
	filename?: string | null,
): string {
	const family = FAMILY_LABELS[iconForAttachment(mime, filename)];
	const ext = extensionOf(filename).toUpperCase();
	if (!ext || ext === family.toUpperCase()) return family;
	return `${ext} ${family.toLowerCase()}`;
}

/**
 * The exact raster types the in-app image viewer may open (PLAN-2392
 * DR-16). Deliberately an allowlist and NOT an `image/` prefix test:
 * `image/svg+xml` carries active content, and a legacy row, a
 * mislabelled upload or an extensionless SVG sniffed as XML can all
 * arrive wearing an `image/*` label. Formats a browser may not decode
 * at all (`image/tiff`, `image/heic`) are excluded for the separate
 * reason that a viewer that silently shows nothing is worse than the
 * file panel.
 *
 * `isImage` survives unchanged as the general "is this a picture"
 * predicate (icon choice, grouping); this is the narrower question of
 * what may be handed to the viewer.
 */
const VIEWER_MIMES: ReadonlySet<string> = new Set([
	'image/png',
	'image/jpeg',
	'image/gif',
	'image/webp',
	'image/avif'
]);

/**
 * Additional types a browser renders honestly in a new tab (PLAN-2392
 * DR-5). PDF and plain text only — every other `text/*` subtype
 * (markdown, CSV, XML) is downloaded or rendered inconsistently across
 * browsers, and office documents, archives and the types the server
 * force-downloads (HTML, JS) never preview. Those surfaces offer
 * Download alone.
 */
const BROWSER_PREVIEW_MIMES: ReadonlySet<string> = new Set([
	'application/pdf',
	'text/plain'
]);

/**
 * The types a BROWSER paints inside an `<img>` tag (BUG-2964).
 *
 * A FOURTH predicate, and it must not be collapsed into `canOpenInViewer`
 * even though the two sets nearly coincide. They answer different questions
 * and differ on exactly one entry:
 *
 *  - `canOpenInViewer` (DR-16) — may the IN-APP viewer open this? It excludes
 *    `image/svg+xml` because SVG carries ACTIVE CONTENT and the viewer opens
 *    it in a context where that matters.
 *  - this one — will the browser PAINT this in an `<img>`? SVG in an `<img>`
 *    runs no script, so the active-content reason does not apply, and SVG has
 *    been embedded this way in existing documents since attachments shipped.
 *    Collapsing the two would silently turn every existing SVG embed into a
 *    file chip — a document-visible regression nothing asked for.
 *
 * HEIC/HEIF are absent for the reason that motivated BUG-2964: Chrome and
 * Firefox decode neither (Safari decodes HEIC), so an `<img>` pointed at HEIC
 * bytes renders the broken-image icon. AVIF IS here — browsers decode it —
 * which is why AVIF stays an image even on a build that derives no thumbnail
 * for it. `image/tiff` is likewise absent, and would be a chip if it were ever
 * added to the upload allowlist.
 */
const IMG_PAINTABLE_MIMES: ReadonlySet<string> = new Set([
	'image/png',
	'image/jpeg',
	'image/gif',
	'image/webp',
	'image/avif',
	'image/svg+xml'
]);

/**
 * Will a browser paint this MIME inside an `<img>`? (BUG-2964)
 *
 * NOT a synonym for `canOpenInViewer` — see IMG_PAINTABLE_MIMES above before
 * "simplifying" one into the other.
 */
export function browserPaintsInImgTag(mime: string | null | undefined): boolean {
	return IMG_PAINTABLE_MIMES.has(normalizeMime(mime));
}

/** May this MIME be opened in the in-app image viewer? (DR-16) */
export function canOpenInViewer(mime: string | null | undefined): boolean {
	return VIEWER_MIMES.has(normalizeMime(mime));
}

/**
 * May this MIME be handed to the browser to display — the viewer's
 * raster set plus PDF and plain text? (DR-5)
 */
export function canBrowserPreview(mime: string | null | undefined): boolean {
	const m = normalizeMime(mime);
	return VIEWER_MIMES.has(m) || BROWSER_PREVIEW_MIMES.has(m);
}

/**
 * The types the IN-APP text preview renders (IDEA-2712 / GitHub #1169).
 *
 * A THIRD predicate, deliberately not an edit to either sibling above.
 * The three answer different questions and only look alike:
 *
 *  - `canOpenInViewer` (DR-16) — may the in-app IMAGE viewer decode this?
 *  - `canBrowserPreview` (DR-5) — may the BROWSER be handed this in a new
 *    tab? For `text/markdown` the honest answer stays NO: the browser
 *    downloads it. Widening DR-5 to reach #1169 would route markdown to
 *    the Open-in-new-tab action (`actions.ts`) and reproduce the exact
 *    download-instead-of-render behaviour the issue reports.
 *  - this one — do WE fetch the bytes and render them ourselves? That is
 *    a question about our own renderer, and it is the only one #1169 asks.
 *
 * NOT A WIDENING OF THE SERVER MIRROR. `internal/attachments/mime.go`'s
 * `inlineSafe` declares itself the mirror of `VIEWER_MIMES` +
 * `BROWSER_PREVIEW_MIMES` — the set the server may send with
 * `Content-Disposition: inline`. Membership in THIS set never adds anything
 * to that pair: we never ask the browser to inline these bytes, we `fetch()`
 * them (which a download disposition does not impede) and render sanitized
 * HTML ourselves. Most of this set is outside the pair, which is what lets
 * `text/markdown` preview in-app while still being served as an attachment.
 * `text/plain` is the exception, and always was: it is in
 * `BROWSER_PREVIEW_MIMES` (so the server inlines it) AND here (so we render
 * it ourselves), and that is harmless for the same reason as before — the
 * renderer fetches bytes and never navigates to the URL. PDF joins it as a
 * second renderer whose MIME is also server-inline-safe, see
 * {@link PDF_PREVIEW_MIMES}.
 *
 * MIME-EXACT, NEVER BY CATEGORY. `CategoryText` server-side CONTAINS the
 * force-download bucket — `text/html` and `text/javascript` are both
 * `CategoryText` (mime.go). A category test would therefore admit exactly
 * the types PLAN-2393 DR-6 forbids inlining. An allowlist excludes them by
 * construction rather than by anyone remembering to.
 *
 * `application/javascript` used to be named here as a third example. It left
 * the server allowlist in BUG-2963 F6 as an unreachable spelling, so the
 * server no longer has a category for it at all — but it stays excluded from
 * the allowlists below, because the string can still reach this client from
 * somewhere that is not our upload door.
 *
 * TEXT AND TABLE HAVE SEPARATE EXACT SETS (TASK-4074). JSON, YAML and TOML
 * use the raw text renderer without parsing or pretty-printing. CSV and TSV
 * have their own bounded, text-only table renderer. XML stays excluded: XML
 * spellings can carry SVG or XHTML, so neither a text category nor a filename
 * may admit them. These client sets are still NOT PART OF THE SERVER MIRROR.
 */
const TEXT_PREVIEW_MIMES: ReadonlySet<string> = new Set([
	'text/plain', 'text/markdown', 'application/json', 'application/yaml', 'application/toml'
]);
const TABLE_PREVIEW_MIMES: ReadonlySet<string> = new Set(['text/csv', 'text/tab-separated-values']);

/**
 * The one type the IN-APP PDF viewer renders (TASK-4075, IDEA-4073, which
 * supersedes PLAN-2393 DR-6 for the in-pane viewer).
 *
 * EXACTLY `application/pdf`: never by category, extension or a `.pdf` name on
 * an `application/octet-stream` row. `x-pdf` and `text/pdf` spellings are not
 * claimed either, since the server stores whatever the sniffer says and the
 * client claims only what it has been shown to render.
 *
 * Like `text/plain` (see {@link TEXT_PREVIEW_MIMES}), this MIME is ALSO in
 * `BROWSER_PREVIEW_MIMES` and the server's `inlineSafe`, which is what drives
 * the toolbar's Open-in-new-tab. That is harmless here: the viewer fetches the
 * bytes and hands them to pdf.js, drawing to a canvas. It never navigates to
 * the URL, never frames it (the server refuses framing, and no CSP here allows
 * `blob:`), and never creates a `blob:` URL.
 */
const PDF_PREVIEW_MIMES: ReadonlySet<string> = new Set(['application/pdf']);

/** May we fetch this MIME for the canvas-only PDF renderer? Exact, never by category. */
export function canPreviewAsPdf(mime: string | null | undefined): boolean {
	return PDF_PREVIEW_MIMES.has(normalizeMime(mime));
}

/**
 * The types the viewer hands to a `<video>` or `<audio>` element (TASK-5336).
 * Exactly the audio and video entries of the server's `inlineSafe` (mime.go),
 * held to it by display.test.ts. Matroska and AVI are absent there and here:
 * browsers do not play them reliably, so they keep the icon and Download.
 */
export const VIDEO_PREVIEW_MIMES: ReadonlySet<string> = new Set(['video/mp4', 'video/webm', 'video/quicktime']);
export const AUDIO_PREVIEW_MIMES: ReadonlySet<string> = new Set([
	'audio/mpeg', 'audio/wav', 'audio/ogg', 'audio/webm', 'audio/flac', 'audio/aac', 'audio/mp4'
]);

/** May the viewer play this MIME as video? Exact, never by category or file name. */
export function canPlayAsVideo(mime: string | null | undefined): boolean {
	return VIDEO_PREVIEW_MIMES.has(normalizeMime(mime));
}

/** May the viewer play this MIME as audio? Exact, never by category or file name. */
export function canPlayAsAudio(mime: string | null | undefined): boolean {
	return AUDIO_PREVIEW_MIMES.has(normalizeMime(mime));
}

/**
 * The two types the in-app SPREADSHEET preview reads (TASK-4076): XLSX and ODS,
 * EXACTLY. Never by category: the server files every office document under
 * `CategoryDocument` (mime.go), so a category test would claim Word and
 * PowerPoint files too. Never by the `spreadsheet` icon family either, which
 * includes legacy `.xls` (BIFF, a different format: TASK-5097). The macro-enabled
 * (`.xlsm`), binary (`.xlsb`) and template spellings are not claimed, and neither
 * is a `.xlsx` NAME on an `application/zip` or `application/octet-stream` row.
 *
 * Not in `BROWSER_PREVIEW_MIMES` or the server's `inlineSafe`: the viewer
 * fetches the bytes and reads them itself (sheets/), and what reaches the page
 * is text in table cells.
 */
const SHEET_PREVIEW_MIMES: ReadonlySet<string> = new Set([
	'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
	'application/vnd.oasis.opendocument.spreadsheet'
]);

/** May we fetch this MIME for the spreadsheet renderer? Exact, never by category. */
export function canPreviewAsSheet(mime: string | null | undefined): boolean {
	return SHEET_PREVIEW_MIMES.has(normalizeMime(mime));
}

/**
 * Which spreadsheet reader a claimed MIME takes, or null when the preview does
 * not claim it. The MIME decides, never the bytes.
 */
export function sheetPreviewFormat(mime: string | null | undefined): 'xlsx' | 'ods' | null {
	const m = normalizeMime(mime);
	if (!SHEET_PREVIEW_MIMES.has(m)) return null;
	return m === 'application/vnd.oasis.opendocument.spreadsheet' ? 'ods' : 'xlsx';
}

/** May we fetch this MIME for the bounded, text-only table renderer? Never by category. */
export function canPreviewAsTable(mime: string | null | undefined): boolean {
	return TABLE_PREVIEW_MIMES.has(normalizeMime(mime));
}

/**
 * May the in-app text preview render this MIME? See
 * {@link TEXT_PREVIEW_MIMES} for the set and the three reasons it is
 * neither a category test nor a widening of `canBrowserPreview`.
 *
 * Fails closed like its siblings: unknown, unresolved and null MIMEs get
 * no renderer, so the surface shows its existing file panel.
 */
export function canPreviewAsText(mime: string | null | undefined): boolean {
	return TEXT_PREVIEW_MIMES.has(normalizeMime(mime));
}

/**
 * Within the text-preview set, is this the MARKDOWN one? (IDEA-2712)
 *
 * Markdown goes through the shared `marked` pipeline; the other text
 * members go into a `<pre>` as text.
 *
 * THE EXTENSION IS CONSULTED, AND IT IS NOT BELT-AND-BRACES — IT IS THE PATH
 * THAT FIRES FOR EVERY ROW UPLOADED BEFORE BUG-2963 F5. Until that change, an
 * uploaded `.md` was stored as **`text/plain`**, not `text/markdown`:
 * `attachments.ValidateUpload` sniffed the bytes with
 * `http.DetectContentType`, which answers `text/plain` for any prose, and
 * returned the SNIFFED entry; the extension was used only to REJECT a
 * mismatch, and `.md` → `text/markdown` shares `CategoryText` with
 * `text/plain`, so nothing rejected and the sniffed type landed in the row.
 * Measured at the time: `ValidateUpload([]byte("# Heading\n..."), "preview.md")`
 * returned `mime="text/plain"`.
 *
 * F5 gave the extension a say in WHICH text type is stored, so a `.md`
 * uploaded now lands as `text/markdown` and the MIME branch above answers it.
 * Existing rows still carry `text/plain`, and nothing migrates them, so the
 * fallback is not vestigial — it is what those rows depend on. A MIME-only
 * test would still be a branch that never runs for them. Every unit test that
 * hand-sets `mime_type: 'text/markdown'` passes anyway, which is precisely why
 * the original defect was found in a browser and not here: those fixtures
 * encoded what the author believed the system stores.
 *
 * The MIME check stays FIRST because it is the stronger signal when present —
 * an explicitly-typed row (a CLI upload that declares the type, or a future
 * server that trusts the extension) should be honoured regardless of filename.
 * The extension is the fallback, and it is gated on the MIME already being in
 * the legacy text/plain MIME so a configuration file cannot become markdown.
 */
const MARKDOWN_EXTENSIONS: ReadonlySet<string> = new Set(['md', 'markdown']);

export function isMarkdownAttachment(
	mime: string | null | undefined,
	filename?: string | null
): boolean {
	if (normalizeMime(mime) === 'text/markdown') return true;
	// Only legacy text/plain needs the extension bridge. A declared JSON, YAML
	// or TOML document stays raw even if its filename ends in .md.
	if (normalizeMime(mime) !== 'text/plain') return false;
	return MARKDOWN_EXTENSIONS.has(extensionOf(filename));
}

/**
 * Byte ceiling above which the text preview offers the existing download
 * affordance instead of rendering (IDEA-2712 / GitHub #1169).
 *
 * THE RECEIPT. Measured 2026-09-01 over two independent populations of
 * real markdown:
 *
 *   | sample                                   |  n | p50    | p90    | max   |
 *   |------------------------------------------|----|--------|--------|-------|
 *   | `*.md` in this repo (no node_modules)    | 25 | 3.6 KB |  42 KB | 82 KB |
 *   | `docs` collection item bodies (workspace) | 63 | 5.0 KB |  13 KB | 23 KB |
 *
 * Authored repo docs and Pad-native documents agree: real markdown is
 * single-digit-to-tens of KB. 1 MiB is ~12x the largest document observed
 * in either sample and ~25x the repo's p99.
 *
 * LOAD CONDITIONS. The cost this bounds is main-thread: `marked` plus
 * DOMPurify plus DOM construction, synchronously, in the viewer.
 *
 * ERROR DIRECTION, chosen deliberately: err toward RENDERING. An unusually
 * large but genuine document still previews; the cap exists for the
 * pathological case a 25 MiB upload bound admits (a log renamed `.md`, a
 * generated dump), not to enforce taste about document length. It sits
 * well under `defaultAttachmentMaxBytes` (25 MiB, handlers_attachments.go)
 * so it has a live range to act in.
 *
 * WHAT IT DOES NOT COVER: a small file that is expensive to render anyway
 * — deeply nested lists, thousands of inline links. Byte count is a proxy
 * for render cost, not a measure of it. If that bites, the answer is a
 * render-time budget, not a smaller byte cap; shrinking this number cannot
 * deliver that fix.
 *
 * Enforced from `size_bytes` METADATA where the surface HAS it — then no bytes
 * are requested at all. Where it does not (`LightboxImage.size_bytes` is
 * `number | null` by declaration, and most producers seed null, leaving the
 * metadata HEAD to fill it) the load necessarily starts first: the response
 * bound holds the line, and the late size re-decides and aborts what is in
 * flight. So the cap always bounds what is RENDERED; it saves the TRANSFER only
 * when the size is known before the load. Claiming otherwise would be false for
 * the common seeding.
 */
export const TEXT_PREVIEW_MAX_BYTES = 1 << 20; // 1 MiB

/** CSV/TSV share the text loader's metadata and streaming response gates. */
export const TABLE_PREVIEW_MAX_BYTES = 2 << 20; // 2 MiB

/**
 * Byte ceiling above which the PDF viewer offers the existing download
 * affordance instead of rendering (TASK-4075).
 *
 * THE RECEIPT. Measured 2026-10-26, Chromium 153, pdf.js 6.4.299 (the real
 * build files, `useWasm: false`) under Pad's real CSP strings. Scan-shaped
 * fixtures (one incompressible 1.08 MB image per page, so file size tracks page
 * count). Fetch, open, render page 1 then the last page at 800 CSS px
 * fit-width; every row painted non-blank with no CSP violation.
 *
 *   | profile             | fixture  | open ms | page 1 ms | last pg ms | renderer RSS MiB |
 *   |---------------------|----------|---------|-----------|------------|------------------|
 *   | desktop, DPR 1      | 5.2 MiB  |      99 |        54 |         27 |         88 -> 162 |
 *   | desktop             | 10.3 MiB |     119 |        54 |         25 |         87 -> 171 |
 *   | desktop             | 20.6 MiB |      92 |        50 |         29 |         88 -> 170 |
 *   | desktop             | 25.8 MiB |     102 |        59 |         27 |         88 -> 178 |
 *   | desktop             | 400 pg text, 1.3 MiB | 101 | 43 |         35 |         88 -> 144 |
 *   | Pixel 7, DPR 2, 4x  | 5.2 MiB  |     103 |       192 |        188 |         90 -> 229 |
 *   | Pixel 7             | 10.3 MiB |     105 |       195 |        185 |         89 -> 245 |
 *   | Pixel 7             | 20.6 MiB |     103 |       221 |        196 |         90 -> 239 |
 *   | Pixel 7             | 25.8 MiB |     132 |       208 |        198 |         90 -> 247 |
 *   | Pixel 7             | 400 pg text, 1.3 MiB | 125 | 227 | 139 |         90 -> 216 |
 *
 * The cost is flat from 5 to 26 MiB: the buffer is transferred to the worker and
 * pages render one at a time, so the driver is the canvas (1600x2070 at DPR 2),
 * not the file. 25 MiB equals today's default upload cap
 * (`defaultAttachmentMaxBytes`, handlers_attachments.go), but it is its OWN
 * constant: an operator who raises uploads must not silently raise the in-pane
 * parse budget.
 *
 * WHAT IT DOES NOT COVER: one image per page, Chromium only, loopback fetch (no
 * network time). A file whose cost is per page (huge vector pages, many images
 * on one page) is bounded by the canvas cap in AttachmentPdfPreview, not by this.
 *
 * Enforced like the text cap: from `size_bytes` metadata where the surface has
 * it (no request at all), else by the response gate while streaming.
 */
export const PDF_PREVIEW_MAX_BYTES = 25 << 20; // 25 MiB

/**
 * Byte ceiling above which the spreadsheet preview offers the existing download
 * affordance instead of reading the workbook (TASK-4076). Compressed bytes, as
 * stored: what is inflated from them is bounded separately, per entry and in
 * total, by the two caps below.
 *
 * THE RECEIPT. Measured 2026-12-10, Chromium 159 (Playwright 1.65) against the built
 * binary on loopback: click on the tile to the first sheet painted at the cell
 * budget (two animation frames after the first cell), the longest main-thread
 * task in that window (PerformanceObserver `longtask`, so 0 means none of 50 ms
 * or more), three runs each, min-max. Generated workbooks, each just under the
 * caps below. Pixel 7 is device emulation with a 4x CPU throttle.
 *
 *   | case                                  | desktop paint | desktop task | Pixel 7 4x paint | Pixel 7 task |
 *   |---------------------------------------|---------------|--------------|------------------|--------------|
 *   | A  8 MiB numeric sheet, 34k x 10      |   609-844 ms  |    67-100 ms |   2420-3059 ms   |   124-201 ms |
 *   | B  6 MiB, 212k shared strings + sheet |  692-1309 ms  |    79-114 ms |   2447-3195 ms   |   174-258 ms |
 *   | C  8 MiB ODS content.xml, 7k x 10     |  470-1036 ms  |    69-120 ms |   1732-2027 ms   |   179-214 ms |
 *   | D  ratio bomb, 64 MiB declaring 100 B |  694-1026 ms* |     0-222 ms |   2981-3511 ms*  |   225-420 ms |
 *   | E  2.9 MiB of random strings          |   758-962 ms  |    66-183 ms |   2118-2488 ms   |   186-380 ms |
 *   | control: 6 KiB workbook, 80 x 6       |   188-524 ms  |       0 ms   |    295-558 ms    |    70-145 ms |
 *   | control: CSV, 1000 x 10 (TASK-4074)   |   110-242 ms  |      0-59 ms |    513-577 ms    |   172-198 ms |
 *   (* D: to the too-large line; the inflate stops at the entry cap.)
 *
 * The first measurement, at the starting caps (5 MiB fetch, 16 MiB per entry,
 * 32 MiB total) and before sheets/zip.ts yielded between chunks, painted a
 * 16 MiB sheet in about 1.1 s desktop and 4.1 s throttled inside ONE task of
 * 0.8-1.0 s (3.5 s throttled): stream reads settle as microtasks, so nothing
 * yielded. With the yield, the same files ran at 56-106 ms desktop and
 * 107-358 ms throttled for their longest task, but still painted in 1.2-1.6 s
 * and 3.9-5.1 s. These caps bring the paint within about 1 s and 3 s.
 *
 * WHAT IS STILL OVER: the longest task. What is left is not the reader, whose
 * slices are 8 ms: it is the table drawing its first step of cells (5000 on
 * desktop, 2500 on a phone), which the shipped CSV preview does too (its
 * control row, and 100-167 ms desktop / 232-403 ms throttled in an earlier
 * run on the same box), and for the bomb, one native inflate step. Neither
 * moves with these caps or with a Worker for the reader.
 *
 * 3 MiB compressed: E is the high-entropy case, about 2.7 inflated bytes per
 * stored byte, so a larger fetch would only download a workbook the 8 MiB entry
 * cap then refuses. Ordinary sheets compress 4-20 times, so they meet the
 * inflate caps long before this one.
 *
 * Enforced like the PDF cap: from `size_bytes` metadata where the surface has it
 * (no request at all), else by the response gate while streaming.
 */
export const SHEET_PREVIEW_MAX_BYTES = 3 << 20; // 3 MiB

/**
 * The fetch ceiling for a type the BYTES loader (viewerBytesLoader) serves, or
 * null when no bytes renderer claims it, in which case the loader asks for
 * nothing. One answer per renderer, so a PDF keeps its own cap and a workbook
 * gets its smaller one.
 */
export function bytesPreviewCap(mime: string | null | undefined): number | null {
	if (canPreviewAsPdf(mime)) return PDF_PREVIEW_MAX_BYTES;
	if (canPreviewAsSheet(mime)) return SHEET_PREVIEW_MAX_BYTES;
	return null;
}

/**
 * Inflate ceiling for ONE zip entry of a spreadsheet preview (TASK-4076).
 * Lowered from the 16 MiB starting value (lead spec ruling 10-26, Q3) by the
 * benchmark receipt on {@link SHEET_PREVIEW_MAX_BYTES}. Charged per decompressed chunk while streaming
 * (sheets/zip.ts `inflateEntry`); an entry's declared size only refuses early
 * and is never trusted as the bound.
 */
export const SHEET_INFLATE_ENTRY_MAX = 8 << 20; // 8 MiB

/**
 * Inflate ceiling across ALL entries read while opening one spreadsheet
 * preview (TASK-4076). Lowered from the 32 MiB starting value by the same
 * receipt. Shared by every entry of one open, so many entries
 * each under the per-entry cap still stop here.
 */
export const SHEET_INFLATE_TOTAL_MAX = 10 << 20; // 10 MiB
