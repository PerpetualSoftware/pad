import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

/**
 * WIRING CONTRACT for the two route ESC guards (TASK-2429).
 *
 * The viewer's Escape has exactly one owner — `escapeStack` — and the only code
 * that runs it is the keydown handler in each of these two route files. Both
 * used to bail on an inline
 * `document.querySelector('dialog[open], [role="dialog"]')`,
 * which the body-portaled viewer now MATCHES; without the shared
 * `hasForeignEscapeOwner()` (which excludes it) the guard returns early, the
 * stack never runs, and Escape closes nothing at all. That is a silent,
 * app-wide dead key.
 *
 * WHY A SOURCE ASSERTION. The unit tests around `Lightbox` drive a
 * ROUTE-SHAPED driver they define themselves, so they prove the shape works —
 * not that either route still calls it. Mounting a SvelteKit route under vitest
 * to prove the real thing costs far more than it is worth (a 2,900-line
 * component, its stores, its data loaders), while the actual regression risk is
 * mundane: someone deletes or reverts the call, or re-inlines the old selector
 * during a merge. A grep-shaped contract catches exactly that, and nothing else
 * pretends to be covered here.
 *
 * TWO THINGS KEEP IT FROM BEING A GREP THAT LIES:
 *   • COMMENTS ARE STRIPPED FIRST. Every one of these strings appears in prose
 *     in these files (this commit added several), so a whole-file search could
 *     be satisfied by a comment while the handler ran unguarded.
 *   • ASSERTIONS ARE SCOPED TO THE HANDLER that actually calls `runTopEscape`,
 *     not to the file. A guard in some unrelated helper is not this contract.
 *
 * The BEHAVIOURAL proof — a real Escape press, in a real browser, closing
 * exactly the viewer and not the pane beneath it — belongs to TASK-2436's
 * Playwright suite (DR-9), together with the inertness and stacking guarantees
 * jsdom cannot see either.
 *
 * TASK-2430 EXTENDS this file rather than starting a new one, because the
 * subject is the same two handlers. It adds the same scoped contract for
 * the ARBITRATION guard plus its ordering against the legacy guard and the nav
 * keys.
 */

const ROUTES = [
	'../../routes/[username]/[workspace]/[collection]/+page.svelte',
	'../../routes/[username]/[workspace]/[collection]/[slug]/+page.svelte',
] as const;

/** The guard call, tolerant of formatting (prettier reflow, added braces). */
const GUARD = /if\s*\(\s*hasForeignEscapeOwner\(\)\s*\)\s*\{?\s*return\s*;/;

/**
 * Source with comments removed. Line comments are matched only when the `//`
 * is not preceded by `:`, so URLs (`https://…`) survive — the point is to drop
 * PROSE, not to be a parser.
 */
function stripComments(source: string): string {
	return source
		.replace(/\/\*[\s\S]*?\*\//g, '')
		.replace(/<!--[\s\S]*?-->/g, '')
		.replace(/(^|[^:])\/\/[^\n]*/g, '$1');
}

/**
 * The body of the function that calls `runTopEscape()`, from its `function`
 * keyword up to that call — i.e. exactly the region the guard must sit in.
 * Returns null when there is no such call at all, which is itself a failure.
 */
function escapeHandlerPrologue(code: string): string | null {
	const call = code.search(/runTopEscape\s*\(/);
	if (call === -1) return null;
	const start = code.lastIndexOf('function ', call);
	if (start === -1) return null;
	return code.slice(start, call);
}

/** The TASK-2430 arbitration bail, tolerant of formatting. */
const ARBITRATION_GUARD = /if\s*\(\s*isBlockedByModal\(\s*null\s*\)\s*\)\s*\{?\s*return\s*;/;

/**
 * The body of the route's WINDOW keydown handler — the one wired to
 * `<svelte:window onkeydown={…}>`. Found by name from that binding rather than
 * hard-coded, and sliced to the next top-level `function` so a guard sitting in
 * some neighbouring helper cannot satisfy these assertions.
 */
function pageKeydownHandler(code: string): string | null {
	const wiring = code.match(/<svelte:window[^>]*onkeydown=\{(\w+)\}/);
	if (!wiring) return null;
	const start = code.search(new RegExp(`function\\s+${wiring[1]}\\s*\\(`));
	if (start === -1) return null;
	const next = code.slice(start + 1).search(/\n\tfunction\s/);
	return next === -1 ? code.slice(start) : code.slice(start, start + 1 + next);
}

describe.each(ROUTES)('ESC guard wiring in %s', (relative) => {
	const source = readFileSync(fileURLToPath(new URL(relative, import.meta.url)), 'utf8');
	const code = stripComments(source);

	it('imports the shared guard from the a11y module', () => {
		expect(code).toMatch(
			/import\s*\{[^}]*\bhasForeignEscapeOwner\b[^}]*\}\s*from\s*'#lib\/a11y\/viewerBackdrop\.ts'/
		);
	});

	it('calls it as an early return INSIDE the handler that runs the stack', () => {
		// Scoped, not file-wide: this is the assertion that would otherwise be
		// satisfiable by prose or by an unrelated helper. `return` (not
		// `preventDefault`) is the point — a foreign modal owns the key outright,
		// so the stack must not run at all.
		const prologue = escapeHandlerPrologue(code);
		expect(prologue).not.toBeNull();
		expect(prologue!).toMatch(GUARD);
	});

	it('does not reach the stack without passing the guard first', () => {
		// The ordering IS the contract: running the stack first would close the
		// viewer out from under a modal that owns the key, and guarding after the
		// fact would do nothing. Falls out of the scoping above — the prologue
		// ends AT the call — so this re-states it against the whole file, where a
		// second, unguarded `runTopEscape` would also show up.
		const occurrences = code.match(/runTopEscape\s*\(/g) ?? [];
		expect(occurrences).toHaveLength(1);
		const guardAt = code.search(GUARD);
		const stackAt = code.search(/runTopEscape\s*\(/);
		expect(guardAt).toBeGreaterThan(-1);
		expect(guardAt).toBeLessThan(stackAt);
	});

	it('forwards the keydown EVENT into the stack (TASK-2448)', () => {
		// The driver half of BUG-2441's fix. The viewer marks the dispatch it
		// consumed so later `window` listeners stand down — and it can only do
		// that if the driver hands it the event. Dropping the argument back to a
		// bare `runTopEscape()` restores the double-close, silently: every unit
		// test still passes, because the marking side is intact and simply never
		// runs. That is precisely the kind of quiet revert a grep contract is
		// here for.
		//
		// The identifier is read from the handler's own signature rather than
		// assumed to be `e`, so a rename can't fail this for the wrong reason.
		const handler = pageKeydownHandler(code);
		expect(handler).not.toBeNull();
		const param = handler!.match(/function\s+\w+\s*\(\s*(\w+)/);
		expect(param).not.toBeNull();
		expect(code).toMatch(new RegExp(`runTopEscape\\s*\\(\\s*${param![1]}\\s*\\)`));
	});
});

/**
 * The collection route is the one whose keydown handler owns MORE than Escape:
 * `j`/`k`/arrows/`Enter`/`Tab` drive list + board navigation. Escape was never
 * the only key at stake, so that half DOES need the arbitration guard — placed
 * BELOW the Escape dispatch (so it cannot swallow the viewer's Escape) and
 * ABOVE the nav switch (so it actually guards it). Both bounds are asserted;
 * either one alone is satisfiable by a guard in the wrong place.
 */
describe('collection route — nav keys are behind the arbitration guard', () => {
	const source = readFileSync(fileURLToPath(new URL(ROUTES[0], import.meta.url)), 'utf8');
	const code = stripComments(source);

	it('imports the arbitration helper from the a11y module', () => {
		expect(code).toMatch(
			/import\s*\{[^}]*\bisBlockedByModal\b[^}]*\}\s*from\s*'#lib\/a11y\/viewerBackdrop\.ts'/
		);
	});

	it('guards AFTER the escape dispatch and BEFORE the nav switch', () => {
		const body = pageKeydownHandler(code);
		expect(body).not.toBeNull();
		const arbitrationAt = body!.search(ARBITRATION_GUARD);
		const escapeDispatchAt = body!.search(/runTopEscape\s*\(/);
		// The `ArrowDown` case is the first arm of the nav switch (j/k/h/l map
		// onto the arrow cases through characterKey(), BUG-3465); `moveBoardFocus`
		// is the board half. Both must be downstream of the guard.
		const navAt = body!.search(/case\s+'ArrowDown'\s*:/);
		const boardAt = body!.search(/moveBoardFocus\s*\(/);
		for (const at of [arbitrationAt, escapeDispatchAt, navAt, boardAt]) {
			expect(at).toBeGreaterThan(-1);
		}
		expect(escapeDispatchAt).toBeLessThan(arbitrationAt);
		expect(arbitrationAt).toBeLessThan(navAt);
		expect(arbitrationAt).toBeLessThan(boardAt);
	});
});

/**
 * TWO FURTHER GLOBAL ESCAPE OWNERS, found by TASK-2430's sweep and
 * NOT in the task's original owner list. Neither route can host an attachment
 * viewer (neither mounts `ItemDetail`, so neither mounts a viewer host), but
 * `+layout.svelte` mounts `CreateWorkspaceModal` / `OpenChildrenDialog` on BOTH
 * — so a native top-layer dialog CAN sit in front of them, and one press would
 * otherwise cancel the dialog and mutate the layer underneath it.
 *
 * The phone Account sheet uses DockedSheet's guard, covered by the account
 * frame's `consoleShellEscape.svelte.test.ts`. The workspace GRAPH
 * route does not: it is a 3d-force-graph host with a WebGL renderer, which
 * jsdom cannot mount, so this source contract — deletion-proof, comment-
 * stripped, scoped to the handler — is the coverage it gets here. Its
 * behavioural proof belongs with TASK-2436.
 */
describe('other global Escape owners carry the arbitration guard', () => {
	const OTHERS = [
		'../../routes/[username]/[workspace]/graph/+page.svelte',
	] as const;

	it.each(OTHERS)('%s guards its window keydown handler', (relative) => {
		const code = stripComments(
			readFileSync(fileURLToPath(new URL(relative, import.meta.url)), 'utf8'),
		);
		expect(code).toMatch(
			/import\s*\{[^}]*\bisBlockedByModal\b[^}]*\}\s*from\s*'#lib\/a11y\/viewerBackdrop\.ts'/
		);
		const body = pageKeydownHandler(code);
		expect(body).not.toBeNull();
		expect(body!).toMatch(ARBITRATION_GUARD);
	});
});
