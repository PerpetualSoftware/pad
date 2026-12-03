// Pure decisions behind the touch-device Edit button (TASK-4988), factored out
// of `ItemDetail.svelte` so they are unit-testable without mounting it.
//
// Two questions live here:
//
//  1. Is the item body held read-only right now? (`computeBodyReadMode`)
//  2. A finger tapped a link in a read-only body: what, if anything, opens?
//     (`planReadonlyLinkTap`)
//
// The second is a security surface: the href is author-controlled markdown. It
// is decided by the PARSED URL, never by a string prefix, and only http(s),
// mailto: and this app's own routes are ever opened.

import { planHrefClick, type HrefClickContext, type HrefClickLike } from '../editor/editorHrefClick';

export interface BodyReadModeInput {
	/** The user chose the Edit button (the server-stored preference). */
	pref: boolean;
	/** The device's PRIMARY pointer is coarse (a finger), not merely a touchscreen. */
	coarse: boolean;
	/** The caller may edit this item. A viewer's body is always read-only already. */
	canEdit: boolean;
	/** The raw markdown editor is showing; it has its own editing surface. */
	rawMode: boolean;
	/** Edit was tapped for THIS item. */
	unlocked: boolean;
}

/**
 * The item body is held read-only: the preference is on, the pointer is coarse,
 * the caller can edit, the rich editor is showing, and Edit has not been tapped
 * for this item. Anything else leaves the body exactly as it is today.
 */
export function computeBodyReadMode({ pref, coarse, canEdit, rawMode, unlocked }: BodyReadModeInput): boolean {
	return pref && coarse && canEdit && !rawMode && !unlocked;
}

/**
 * What `planHrefClick` needs, plus `base`: the page's current URL
 * (`location.href`). The href is resolved against it, so a fragment-only or
 * path-relative link means what it means on this page. Only the ORIGIN of the
 * result is trusted to decide where the link goes.
 */
export interface ReadonlyLinkTapContext extends HrefClickContext {
	base: string;
}

export type ReadonlyLinkTapPlan =
	// A modifier or middle click: the browser's own behaviour, which for an
	// editor anchor (data-href, no href) is nothing. The caller does nothing.
	| { kind: 'passthrough' }
	// Not a link this surface opens: an empty or unparseable href, or a scheme
	// that is not on the list. The caller does nothing.
	| { kind: 'ignore' }
	// An item of this workspace, with a pane host wired: drill the pane.
	| { kind: 'pane'; href: string }
	// Another route of this app: SPA navigation.
	| { kind: 'goto'; href: string }
	// http(s) on another origin: a new tab, with rel noopener noreferrer.
	| { kind: 'external'; href: string }
	// A full page load: a `/-/r/` resolver link, which only the server answers,
	// and mailto:.
	| { kind: 'assign'; href: string };

const IGNORE: ReadonlyLinkTapPlan = { kind: 'ignore' };
const PASSTHROUGH: ReadonlyLinkTapPlan = { kind: 'passthrough' };

// What the URL parser drops before it looks at a scheme: tab, LF and CR
// anywhere, and C0 controls and spaces at either end. Mirrored here only to
// tell an empty href from one that resolves to the page itself.
const STRIPPED_ANYWHERE = /[\t\n\r]/g;
const STRIPPED_AT_EDGES = /^[\u0000- ]+|[\u0000- ]+$/g;

function isPlainTap(e: HrefClickLike): boolean {
	return e.button === 0 && !e.ctrlKey && !e.metaKey && !e.shiftKey && !e.altKey;
}

/**
 * Decide what a tap on a link in a read-only body does.
 *
 * The href is resolved with `new URL(href, ctx.base)` and everything is decided
 * on the result, so a scheme hidden by case, whitespace or control characters
 * (` JaVaScRiPt:`, `java\tscript:`) is the scheme it really is, and a link that
 * only LOOKS relative (`//host`, `/\host`, `\\host`) is the other origin it
 * really is. "Internal" means the parsed origin equals the page's origin; only
 * then may it reach the pane or `goto`, through `planHrefClick`, with the
 * parsed path rather than the author's string.
 *
 * Allow-list: this app's own origin, http(s) elsewhere, and `mailto:`. Every
 * other scheme (javascript:, data:, vbscript:, blob:, file:, pad-attachment:,
 * ...) is ignored.
 */
export function planReadonlyLinkTap(e: HrefClickLike, href: string, ctx: ReadonlyLinkTapContext): ReadonlyLinkTapPlan {
	if (href.replace(STRIPPED_ANYWHERE, '').replace(STRIPPED_AT_EDGES, '') === '') return IGNORE;

	let url: URL;
	let pageOrigin: string;
	try {
		url = new URL(href, ctx.base);
		pageOrigin = new URL(ctx.base).origin;
	} catch {
		return IGNORE;
	}

	if (url.protocol === 'mailto:') {
		return isPlainTap(e) ? { kind: 'assign', href: url.href } : PASSTHROUGH;
	}
	// The protocol is checked before the origin: a blob: URL reports the origin
	// of the URL inside it, so the origin alone would let it through.
	if (url.protocol !== 'http:' && url.protocol !== 'https:') return IGNORE;
	// An opaque page origin ("null") cannot be matched against anything.
	if (pageOrigin === 'null') return IGNORE;

	if (url.origin !== pageOrigin) {
		return isPlainTap(e) ? { kind: 'external', href: url.href } : PASSTHROUGH;
	}

	const internal = url.pathname + url.search + url.hash;
	const plan = planHrefClick(e, internal, ctx);
	// planHrefClick calls the cross-workspace resolver `external` because only a
	// full load reaches the server route behind it; here that is a same-origin
	// path, not another site.
	if (plan.kind === 'external') return { kind: 'assign', href: plan.href };
	return plan;
}
