// Pure decisions behind the touch-device Edit mode (TASK-4988 / TASK-4990),
// factored out of `ItemDetail.svelte` so they are unit-testable without
// mounting it.
//
// Five questions live here:
//
//  1. Is the item body held read-only right now? (`computeBodyReadMode`)
//  2. Is the floating Edit/Done button shown? (`showBodyEditFab`)
//  3. Do two taps complete a double-tap? (`isDoubleTap`)
//  4. What does a non-link tap in a read-only body do — edit, hint, or wait?
//     (`planReadonlyTap`)
//  5. A finger tapped a link in a read-only body: what, if anything, opens?
//     (`planReadonlyLinkTap`)
//
// The last is a security surface: the href is author-controlled markdown. It
// is decided by the PARSED URL, never by a string prefix, and only http(s),
// mailto: and this app's own routes are ever opened.

import { isCrossWorkspaceHref } from '#lib/collections/paneTarget.ts';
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

export interface BodyEditFabInput {
	/** The user chose the Edit button (the server-stored preference). */
	pref: boolean;
	/** The device's PRIMARY pointer is coarse (a finger), not merely a touchscreen. */
	coarse: boolean;
	/** The caller may edit this item. A viewer's body is always read-only already. */
	canEdit: boolean;
	/** The raw markdown editor is showing; it has its own editing surface. */
	rawMode: boolean;
	/** The editor is frozen while peeking from the other side of a split pane. */
	peeking: boolean;
	/** The editor is held read-only by a collab recovery freeze. */
	recoveryFrozen: boolean;
	/** The Chat surface is currently open over the page. */
	chatOpen: boolean;
}

/**
 * The floating Edit/Done button is shown. Same gate as the old band button,
 * plus: not while the Chat surface is open.
 */
export function showBodyEditFab({
	pref,
	coarse,
	canEdit,
	rawMode,
	peeking,
	recoveryFrozen,
	chatOpen,
}: BodyEditFabInput): boolean {
	return pref && coarse && canEdit && !rawMode && !peeking && !recoveryFrozen && !chatOpen;
}

export interface TapPoint {
	t: number;
	x: number;
	y: number;
}

/**
 * How far below the top of the visible body the Edit button puts the caret:
 * clear of the sticky top bar, on the first line a reader can see.
 */
export const EDIT_CARET_INSET_PX = 72;

/**
 * Where the floating Edit button puts the caret, in client coordinates: the
 * first body text in view (the horizontal centre, EDIT_CARET_INSET_PX under
 * whichever is lower, the body's top or the screen's). The caller resolves it
 * with `posAtCoords` and focuses WITHOUT scrolling, so a reader deep in the
 * body stays where they are; `focus()` alone restores the start of the
 * document and scrolls to it. Null when that point is not on the body (the
 * body starts below the fold, has scrolled away above, or is not laid out):
 * the caller then focuses as before.
 */
export function editCaretPoint(
	rect: { left: number; top: number; width: number; bottom: number },
	viewportHeight: number
): { left: number; top: number } | null {
	if (!(rect.width > 0)) return null;
	const top = Math.max(rect.top, 0) + EDIT_CARET_INSET_PX;
	if (top >= Math.min(rect.bottom, viewportHeight)) return null;
	return { left: rect.left + rect.width / 2, top };
}

export const DOUBLE_TAP_MS = 350;
export const DOUBLE_TAP_PX = 24;

/**
 * `next` completes a double tap begun by `prev`: at most DOUBLE_TAP_MS later
 * (inclusive) and within DOUBLE_TAP_PX (inclusive, Euclidean) of it. A null
 * prev, a negative interval, or anything outside either bound is not a double
 * tap.
 */
export function isDoubleTap(prev: TapPoint | null, next: TapPoint): boolean {
	if (!prev) return false;
	const dt = next.t - prev.t;
	if (!(dt >= 0 && dt <= DOUBLE_TAP_MS)) return false;
	const dx = next.x - prev.x;
	const dy = next.y - prev.y;
	return dx * dx + dy * dy <= DOUBLE_TAP_PX * DOUBLE_TAP_PX;
}

export const HINT_TAPS = 3;
export const HINT_WINDOW_MS = 1500;

export interface ReadonlyTapState {
	/** Previous uncompleted single tap, used to recognize a double-tap. */
	last: TapPoint | null;
	/** Timestamps of uncompleted single taps within the hint sliding window. */
	singles: number[];
}

export const INITIAL_READONLY_TAP: ReadonlyTapState = { last: null, singles: [] };

export type ReadonlyTapAction = 'edit' | 'hint' | 'none';

/**
 * Decide what a non-link tap on a read-only body does, returning the action and
 * the next tap state without mutating the input state:
 *
 *  - An empty body unlocks on a single tap (`edit`) and resets the state.
 *  - A tap that completes a double-tap with `state.last` unlocks (`edit`) and
 *    resets the state.
 *  - Otherwise the tap is recorded in a sliding window of `HINT_WINDOW_MS`
 *    (inclusive); once `HINT_TAPS` uncompleted single taps land in the window,
 *    return `hint` and restart the count, keeping this tap as `last` so the
 *    next tap can still complete a double-tap.
 */
export function planReadonlyTap(
	state: ReadonlyTapState,
	next: TapPoint,
	opts: { empty: boolean }
): { action: ReadonlyTapAction; state: ReadonlyTapState } {
	if (opts.empty) {
		return { action: 'edit', state: { last: null, singles: [] } };
	}
	if (isDoubleTap(state.last, next)) {
		return { action: 'edit', state: { last: null, singles: [] } };
	}
	const singles = [...state.singles, next.t].filter((s) => {
		const dt = next.t - s;
		return dt >= 0 && dt <= HINT_WINDOW_MS;
	});
	if (singles.length >= HINT_TAPS) {
		// The count starts over, but this tap stays the previous one: a user who
		// reacts by double-tapping completes the double tap with their next tap.
		return { action: 'hint', state: { last: next, singles: [] } };
	}
	return { action: 'none', state: { last: next, singles } };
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

// A path that is this origin's own and nothing else: one leading slash. `//x`
// and `/\x` are how an author writes another host, and a bare string handed to
// location.assign (or goto) is read that way. The URL parser turns `\` into `/`
// in an http(s) path, so `/\` never survives into `url.pathname`; the test
// stays so the guarantee does not rest on that.
function isOwnPath(path: string): boolean {
	return path.startsWith('/') && !path.startsWith('//') && !path.startsWith('/\\');
}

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

	// The parsed PATH can still start with `//` even though the origin matched:
	// `https://page//host/x` and `/.//host/x` both parse to the path `//host/x`.
	// It is never a Pad route, and as a bare string it is a protocol-relative URL
	// that planHrefClick calls external.
	if (!isOwnPath(url.pathname)) return IGNORE;

	const internal = url.pathname + url.search + url.hash;
	const plan = planHrefClick(e, internal, ctx);
	if (plan.kind === 'external') {
		// planHrefClick returns `external` for two things: the `/-/r/` resolver
		// (editorHrefClick.ts, `isInternal && isCrossWorkspaceHref(href)`), which
		// only a full load reaches, and any path that is not internal. Only the
		// first is ours to assign; anything else is not a route of this app.
		return isOwnPath(plan.href) && isCrossWorkspaceHref(plan.href)
			? { kind: 'assign', href: plan.href }
			: IGNORE;
	}
	return plan;
}
