/**
 * The attachment SURFACE-RENDERER registry (PLAN-2392 phase 3c-i / TASK-2476,
 * the seam PLAN-2393 extends).
 *
 * A surface (today just the image viewer) draws an attachment through one of a
 * small, CLOSED set of renderers. This function is the single decision of WHICH
 * one — a string id, not a component handshake: the consumer maps the id to its
 * own markup arm internally, so a new renderer is a new id here plus an arm
 * there, nothing wired across a boundary.
 *
 * TODAY THERE ARE SEVEN. `'raster-image'` is exactly the DR-16 raster allowlist
 * (`canOpenInViewer`). `'text'` is the in-app text preview (`canPreviewAsText`,
 * IDEA-2712 / GitHub #1169) — prose and raw code/configuration, rendered by us from bytes
 * we fetch, never handed to the browser to inline. Everything else — an
 * unsafe/active type like SVG, an office document, an archive, or an UNRESOLVED
 * (null) MIME — returns `null`, which the consumer renders as its no-bytes ICON
 * FALLBACK. `'table'` claims exactly CSV/TSV through `canPreviewAsTable`,
 * rendered as text cells. `'pdf'` claims exactly `application/pdf` through
 * `canPreviewAsPdf` (TASK-4075): fetched bytes, drawn to a canvas by pdf.js.
 * `'sheet'` claims exactly XLSX and ODS through `canPreviewAsSheet` (TASK-4076):
 * fetched bytes, read by our own bounded zip and XML readers (sheets/) and
 * shown through the table renderer as text cells. Legacy `.xls` is not claimed.
 * `'video'` and `'audio'` claim exactly the server's inline-safe media types through
 * `canPlayAsVideo` / `canPlayAsAudio` (TASK-5336): the one pair whose bytes the
 * browser streams itself, into a media element, with no loader of ours.
 * The `null` arm stays the fallback for what no renderer claims.
 *
 * ORDER IS NOT ARBITRARY: the seven predicates are disjoint exact allowlists, so the sequence below
 * cannot change an answer. It is written image-first only to match the union's
 * declaration order.
 *
 * WHY IT WRAPS `canOpenInViewer` RATHER THAN RESTATING THE ALLOWLIST. DR-16 puts
 * "what may this MIME become on screen" in ONE module (the display helpers) on
 * purpose — a second copy of the raster list is a second thing to forget when
 * the allowlist changes. This is the RENDERER-selection view of that one answer,
 * not a competing source of truth: `'raster-image'` is defined AS the set
 * `canOpenInViewer` admits.
 *
 * IT FAILS CLOSED, like the predicate it wraps: a null / unknown / unresolved
 * MIME is not a renderer, so the caller shows the fallback, never a guessed arm.
 */
import {
	canOpenInViewer,
	canPreviewAsText,
	canPreviewAsTable,
	canPreviewAsPdf,
	canPreviewAsSheet,
	canPlayAsVideo,
	canPlayAsAudio
} from '#lib/attachments/display.ts';

/**
 * The renderers a surface can draw an attachment through. A string-id union so
 * a renderer can be added without a component contract; the consumer switches on
 * the id. `'text'` arrived that way (IDEA-2712), then `'pdf'` (TASK-4075),
 * `'sheet'` (TASK-4076), and `'video'` / `'audio'` (TASK-5336).
 */
export type SurfaceRendererId = 'raster-image' | 'text' | 'table' | 'pdf' | 'sheet' | 'video' | 'audio';

/**
 * The renderer for a MIME, or `null` when none claims it (→ the icon fallback).
 * `'raster-image'` is exactly the DR-16 raster allowlist and `'text'` exactly the
 * `canPreviewAsText` allowlist; unsafe, unknown and unresolved (null) MIMEs all
 * return `null`. In particular the force-download bucket (`text/html` and
 * `text/javascript` — both `CategoryText` server-side; `application/javascript`
 * left that allowlist in BUG-2963 F6 but is still excluded here, since the
 * string can arrive from outside our upload door) claims no renderer, per
 * PLAN-2393 DR-6.
 */
export function getSurfaceRenderer(mime: string | null): SurfaceRendererId | null {
	if (canOpenInViewer(mime)) return 'raster-image';
	if (canPreviewAsText(mime)) return 'text';
	if (canPreviewAsTable(mime)) return 'table';
	if (canPreviewAsPdf(mime)) return 'pdf';
	if (canPreviewAsSheet(mime)) return 'sheet';
	if (canPlayAsVideo(mime)) return 'video';
	if (canPlayAsAudio(mime)) return 'audio';
	return null;
}
