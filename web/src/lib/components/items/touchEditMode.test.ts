import { describe, it, expect } from 'vitest';
import {
	computeBodyReadMode,
	showBodyEditFab,
	isDoubleTap,
	editCaretPoint,
	EDIT_CARET_INSET_PX,
	DOUBLE_TAP_MS,
	DOUBLE_TAP_PX,
	HINT_TAPS,
	HINT_WINDOW_MS,
	INITIAL_READONLY_TAP,
	planReadonlyTap,
	planReadonlyLinkTap,
	type BodyEditFabInput,
	type ReadonlyLinkTapContext,
	type ReadonlyLinkTapPlan,
	type ReadonlyTapState,
} from './touchEditMode';

// TASK-4988: the item body is read-only on a coarse-pointer device when the
// user chose the Edit-button mode, and a tap on a body link then opens it.

describe('computeBodyReadMode', () => {
	// Every combination of the five inputs: read mode is exactly
	// "pref AND coarse AND canEdit AND NOT rawMode AND NOT unlocked".
	const bools = [false, true];
	const rows: Array<[boolean, boolean, boolean, boolean, boolean]> = [];
	for (const pref of bools)
		for (const coarse of bools)
			for (const canEdit of bools)
				for (const rawMode of bools)
					for (const unlocked of bools) rows.push([pref, coarse, canEdit, rawMode, unlocked]);

	it.each(rows)('pref=%s coarse=%s canEdit=%s rawMode=%s unlocked=%s', (pref, coarse, canEdit, rawMode, unlocked) => {
		const want = pref && coarse && canEdit && !rawMode && !unlocked;
		expect(computeBodyReadMode({ pref, coarse, canEdit, rawMode, unlocked })).toBe(want);
	});

	it('is on for exactly one of the 32 rows', () => {
		const on = rows.filter(([pref, coarse, canEdit, rawMode, unlocked]) =>
			computeBodyReadMode({ pref, coarse, canEdit, rawMode, unlocked })
		);
		expect(on).toEqual([[true, true, true, false, false]]);
	});

	it('the default preference (off) never locks the body, on any pointer', () => {
		for (const coarse of bools)
			expect(computeBodyReadMode({ pref: false, coarse, canEdit: true, rawMode: false, unlocked: false })).toBe(false);
	});

	it('a fine pointer never locks the body, whatever the preference', () => {
		expect(computeBodyReadMode({ pref: true, coarse: false, canEdit: true, rawMode: false, unlocked: false })).toBe(false);
	});
});

describe('showBodyEditFab', () => {
	const allGood: BodyEditFabInput = {
		pref: true,
		coarse: true,
		canEdit: true,
		rawMode: false,
		peeking: false,
		recoveryFrozen: false,
		chatOpen: false,
	};

	it('is true when pref, coarse and canEdit are true and rawMode, peeking, recoveryFrozen and chatOpen are false', () => {
		expect(showBodyEditFab(allGood)).toBe(true);
	});

	it.each<[string, Partial<BodyEditFabInput>]>([
		['pref=false', { pref: false }],
		['coarse=false', { coarse: false }],
		['canEdit=false', { canEdit: false }],
		['rawMode=true', { rawMode: true }],
		['peeking=true', { peeking: true }],
		['recoveryFrozen=true', { recoveryFrozen: true }],
		['chatOpen=true', { chatOpen: true }],
	])('flipping %s makes it false', (_label, flip) => {
		expect(showBodyEditFab({ ...allGood, ...flip })).toBe(false);
	});
});

// Edit from deep in the body: the caret goes to the first text in view, so the
// page does not jump back to the start of the document.
describe('editCaretPoint', () => {
	const vh = 844;
	it('a body that fills the screen: the horizontal centre, just under the top inset', () => {
		expect(editCaretPoint({ left: 20, top: -3000, width: 350, bottom: 4000 }, vh)).toEqual({ left: 195, top: EDIT_CARET_INSET_PX });
	});
	it('a body starting below the top inset: just under its own top', () => {
		expect(editCaretPoint({ left: 20, top: 300, width: 350, bottom: 4000 }, vh)).toEqual({ left: 195, top: 300 + EDIT_CARET_INSET_PX });
	});
	it('a body that starts below the fold: none, so focus falls back to the start', () => {
		expect(editCaretPoint({ left: 20, top: vh - 10, width: 350, bottom: vh + 2000 }, vh)).toBeNull();
	});
	it('a body scrolled entirely above the screen: none', () => {
		expect(editCaretPoint({ left: 20, top: -3000, width: 350, bottom: 40 }, vh)).toBeNull();
	});
	it('an unlaid-out body (all zeros): none', () => {
		expect(editCaretPoint({ left: 0, top: 0, width: 0, bottom: 0 }, vh)).toBeNull();
	});
});

describe('isDoubleTap', () => {
	const p0 = { t: 1000, x: 100, y: 200 };

	it('returns false when prev is null', () => {
		expect(isDoubleTap(null, p0)).toBe(false);
	});

	it('returns true at dt=0 and distance=0', () => {
		expect(isDoubleTap(p0, { t: 1000, x: 100, y: 200 })).toBe(true);
	});

	it('returns true at the inclusive time bound (dt=350)', () => {
		expect(DOUBLE_TAP_MS).toBe(350);
		expect(isDoubleTap(p0, { t: 1000 + DOUBLE_TAP_MS, x: 100, y: 200 })).toBe(true);
	});

	it('returns false past the time bound (dt=351)', () => {
		expect(isDoubleTap(p0, { t: 1000 + DOUBLE_TAP_MS + 1, x: 100, y: 200 })).toBe(false);
	});

	it('returns true at the inclusive Euclidean distance bound (dx=24, dy=0)', () => {
		expect(DOUBLE_TAP_PX).toBe(24);
		expect(isDoubleTap(p0, { t: 1100, x: 100 + DOUBLE_TAP_PX, y: 200 })).toBe(true);
	});

	it('returns false just past the Euclidean distance bound (dx=17, dy=17 ≈ 24.04)', () => {
		expect(isDoubleTap(p0, { t: 1100, x: 100 + 17, y: 200 + 17 })).toBe(false);
	});

	it('returns false for a negative time interval', () => {
		expect(isDoubleTap(p0, { t: 999, x: 100, y: 200 })).toBe(false);
	});
});

describe('planReadonlyTap', () => {
	const at = (t: number, x = 100, y = 200) => ({ t, x, y });

	it('empty body: a single tap returns edit and resets state', () => {
		const res = planReadonlyTap(INITIAL_READONLY_TAP, at(1000), { empty: true });
		expect(res).toEqual({ action: 'edit', state: INITIAL_READONLY_TAP });
	});

	it('non-empty body: a double tap returns edit and resets state', () => {
		const r1 = planReadonlyTap(INITIAL_READONLY_TAP, at(1000), { empty: false });
		expect(r1.action).toBe('none');
		const r2 = planReadonlyTap(r1.state, at(1100), { empty: false });
		expect(r2).toEqual({ action: 'edit', state: INITIAL_READONLY_TAP });
	});

	it('three spaced single taps within 1500 ms return hint on the third and none before', () => {
		expect(HINT_TAPS).toBe(3);
		expect(HINT_WINDOW_MS).toBe(1500);

		const r1 = planReadonlyTap(INITIAL_READONLY_TAP, at(0), { empty: false });
		expect(r1.action).toBe('none');
		const r2 = planReadonlyTap(r1.state, at(500), { empty: false });
		expect(r2.action).toBe('none');
		const r3 = planReadonlyTap(r2.state, at(1000), { empty: false });
		expect(r3).toEqual({ action: 'hint', state: { last: at(1000), singles: [] } });
	});

	it('third single tap at exactly 1500 ms after the first returns hint', () => {
		const r1 = planReadonlyTap(INITIAL_READONLY_TAP, at(0), { empty: false });
		const r2 = planReadonlyTap(r1.state, at(750), { empty: false });
		const r3 = planReadonlyTap(r2.state, at(1500), { empty: false });
		expect(r3).toEqual({ action: 'hint', state: { last: at(1500), singles: [] } });
	});

	it('third single tap at 1501 ms after the first returns none', () => {
		const r1 = planReadonlyTap(INITIAL_READONLY_TAP, at(0), { empty: false });
		const r2 = planReadonlyTap(r1.state, at(750), { empty: false });
		const r3 = planReadonlyTap(r2.state, at(1501), { empty: false });
		expect(r3.action).toBe('none');
		expect(r3.state.singles).toEqual([750, 1501]);
	});

	it('after a hint, a fourth tap alone returns none and three more trigger hint again', () => {
		let state = INITIAL_READONLY_TAP;
		for (const t of [0, 500, 1000]) {
			const res = planReadonlyTap(state, at(t), { empty: false });
			state = res.state;
			if (t === 1000) expect(res.action).toBe('hint');
		}
		// Fourth tap starts a fresh count.
		const r4 = planReadonlyTap(state, at(1500), { empty: false });
		expect(r4.action).toBe('none');
		const r5 = planReadonlyTap(r4.state, at(2000), { empty: false });
		expect(r5.action).toBe('none');
		const r6 = planReadonlyTap(r5.state, at(2500), { empty: false });
		expect(r6).toEqual({ action: 'hint', state: { last: at(2500), singles: [] } });
	});

	it('the tap that raises the hint can still start a double tap', () => {
		const r1 = planReadonlyTap(INITIAL_READONLY_TAP, at(0), { empty: false });
		const r2 = planReadonlyTap(r1.state, at(600), { empty: false });
		const r3 = planReadonlyTap(r2.state, at(1200), { empty: false });
		expect(r3.action).toBe('hint');
		const r4 = planReadonlyTap(r3.state, at(1300), { empty: false });
		expect(r4).toEqual({ action: 'edit', state: INITIAL_READONLY_TAP });
	});

	it('a double tap in the middle resets the single-tap count', () => {
		const r1 = planReadonlyTap(INITIAL_READONLY_TAP, at(0), { empty: false });
		const r2 = planReadonlyTap(r1.state, at(500), { empty: false });
		// Double tap completes with the tap at 500.
		const r3 = planReadonlyTap(r2.state, at(600), { empty: false });
		expect(r3).toEqual({ action: 'edit', state: INITIAL_READONLY_TAP });
		// Next single tap starts from 1, not 3.
		const r4 = planReadonlyTap(r3.state, at(1100), { empty: false });
		expect(r4.action).toBe('none');
		expect(r4.state.singles).toEqual([1100]);
	});

	it('sliding window drops taps older than 1500 ms and keeps newer ones', () => {
		const r1 = planReadonlyTap(INITIAL_READONLY_TAP, at(0), { empty: false });
		expect(r1.action).toBe('none');
		const r2 = planReadonlyTap(r1.state, at(1000), { empty: false });
		expect(r2.action).toBe('none');
		// 1600 - 0 > 1500 drops 0, leaving [1000, 1600].
		const r3 = planReadonlyTap(r2.state, at(1600), { empty: false });
		expect(r3.action).toBe('none');
		expect(r3.state.singles).toEqual([1000, 1600]);
		// 2400 - 1000 = 1400 <= 1500 keeps [1000, 1600, 2400] -> hint.
		const r4 = planReadonlyTap(r3.state, at(2400), { empty: false });
		expect(r4).toEqual({ action: 'hint', state: { last: at(2400), singles: [] } });
	});

	it('does not mutate the input state', () => {
		const input: ReadonlyTapState = { last: at(0), singles: [0] };
		Object.freeze(input);
		Object.freeze(input.singles);
		const res = planReadonlyTap(input, at(500), { empty: false });
		expect(res.action).toBe('none');
		expect(input.last).toEqual(at(0));
		expect(input.singles).toEqual([0]);
		expect(res.state.singles).toEqual([0, 500]);
	});
});

// A left-click with no modifiers held.
const tap = { button: 0, ctrlKey: false, metaKey: false, shiftKey: false, altKey: false };

const COLLS = new Map([
	['tasks', 'TASK'],
	['docs', 'DOC'],
]);
const BASE = 'https://pad.example/alice/myws/tags/bug?view=list';
function ctx(overrides: Partial<ReadonlyLinkTapContext> = {}): ReadonlyLinkTapContext {
	return { hasOnOpenTarget: true, wsSlug: 'myws', collectionPrefixes: COLLS, base: BASE, ...overrides };
}
// Every plan any test below asks for, with the page it was asked on, so the
// closing property test covers the whole case table and cannot drift from it.
const emitted: Array<{ href: string; base: string; plan: ReadonlyLinkTapPlan }> = [];
const plan = (href: string, c: Partial<ReadonlyLinkTapContext> = {}, e = tap) => {
	const context = ctx(c);
	const p = planReadonlyLinkTap(e, href, context);
	emitted.push({ href, base: context.base, plan: p });
	return p;
};

describe('planReadonlyLinkTap: same-origin links route inside the app', () => {
	it('a current-workspace item link drills the pane', () => {
		expect(plan('/alice/myws/tasks/TASK-5')).toEqual({ kind: 'pane', href: '/alice/myws/tasks/TASK-5' });
	});

	it('the same link with no pane host navigates', () => {
		expect(plan('/alice/myws/tasks/TASK-5', { hasOnOpenTarget: false })).toEqual({
			kind: 'goto',
			href: '/alice/myws/tasks/TASK-5',
		});
	});

	it('an app route that is not an item navigates', () => {
		expect(plan('/alice/myws/tags/bug')).toEqual({ kind: 'goto', href: '/alice/myws/tags/bug' });
	});

	it('an absolute URL on the same origin is internal too, and is routed by its path', () => {
		expect(plan('https://pad.example/alice/myws/tasks/TASK-5?x=1#top')).toEqual({
			kind: 'pane',
			href: '/alice/myws/tasks/TASK-5?x=1#top',
		});
		expect(plan('https://pad.example/alice/myws/tags/bug')).toEqual({ kind: 'goto', href: '/alice/myws/tags/bug' });
	});

	it('a fragment-only link stays on the current page', () => {
		expect(plan('#notes')).toEqual({ kind: 'goto', href: '/alice/myws/tags/bug?view=list#notes' });
	});

	it('the cross-workspace resolver needs a full page load, not goto', () => {
		expect(plan('/-/r/abc123')).toEqual({ kind: 'assign', href: '/-/r/abc123' });
	});
});

describe('planReadonlyLinkTap: the decision is by the parsed URL, never a string prefix', () => {
	// Each of these starts with a slash or backslash, so a prefix test calls it
	// relative. The parser resolves it to another origin.
	it.each([
		['//evil.example/phish', 'https://evil.example/phish'],
		['/\\evil.example/phish', 'https://evil.example/phish'],
		['\\\\evil.example/phish', 'https://evil.example/phish'],
		['\\/evil.example/phish', 'https://evil.example/phish'],
		['/\\/evil.example/phish', 'https://evil.example/phish'],
	])('%j resolves to another origin: external, never goto or pane', (href, resolved) => {
		const p = plan(href);
		expect(p).toEqual({ kind: 'external', href: resolved });
		expect(p.kind).not.toBe('goto');
		expect(p.kind).not.toBe('pane');
	});

	it('a protocol-relative link takes the page scheme', () => {
		expect(plan('//evil.example/x', { base: 'http://pad.example/ws' })).toEqual({
			kind: 'external',
			href: 'http://evil.example/x',
		});
	});

	it('an absolute URL on another origin is external even when it names this workspace', () => {
		expect(plan('https://evil.example/alice/myws/tasks/TASK-5')).toEqual({
			kind: 'external',
			href: 'https://evil.example/alice/myws/tasks/TASK-5',
		});
	});

	it('a look-alike host is another origin', () => {
		expect(plan('https://pad.example.evil.example/alice/myws/tasks/TASK-5').kind).toBe('external');
		expect(plan('https://pad.example@evil.example/alice/myws/tasks/TASK-5')).toEqual({
			kind: 'external',
			href: 'https://pad.example@evil.example/alice/myws/tasks/TASK-5',
		});
		// Same host, other scheme or port: not the same origin.
		expect(plan('http://pad.example/alice/myws/tasks/TASK-5').kind).toBe('external');
		expect(plan('https://pad.example:8443/alice/myws/tasks/TASK-5').kind).toBe('external');
	});
});

describe('planReadonlyLinkTap: allow-list', () => {
	it('http and https go to the external path', () => {
		expect(plan('https://example.com/a?b=1#c')).toEqual({ kind: 'external', href: 'https://example.com/a?b=1#c' });
		expect(plan('http://example.com/')).toEqual({ kind: 'external', href: 'http://example.com/' });
	});

	it('mailto is assigned', () => {
		expect(plan('mailto:dana@example.com')).toEqual({ kind: 'assign', href: 'mailto:dana@example.com' });
		expect(plan('mailto:dana@example.com?subject=Hi')).toEqual({
			kind: 'assign',
			href: 'mailto:dana@example.com?subject=Hi',
		});
	});

	it.each([
		'javascript:alert(1)',
		'data:text/html,<script>alert(1)</script>',
		'vbscript:msgbox(1)',
		'pad-attachment:11111111-2222-4333-8444-555555555555',
		'blob:https://pad.example/1234',
		'file:///etc/passwd',
		'ftp://example.com/x',
		'tel:+15555550100',
		'sms:+15555550100',
		'intent://scan/#Intent;scheme=zxing;end',
		'chrome-extension://abc/page.html',
		'about:blank',
		'ws://example.com/socket',
	])('%j is ignored', (href) => {
		expect(plan(href)).toEqual({ kind: 'ignore' });
	});

	it('empty, blank and unparseable hrefs are ignored', () => {
		expect(plan('')).toEqual({ kind: 'ignore' });
		expect(plan('   ')).toEqual({ kind: 'ignore' });
		expect(plan('\t\n')).toEqual({ kind: 'ignore' });
		expect(plan('http://')).toEqual({ kind: 'ignore' });
		expect(plan('https://[::1')).toEqual({ kind: 'ignore' });
		expect(plan('http://exa mple.com')).toEqual({ kind: 'ignore' });
		expect(plan('http://a b/')).toEqual({ kind: 'ignore' });
	});

	it('nothing unparseable reaches goto, even with a base that cannot resolve it', () => {
		expect(plan('/alice/myws/tasks/TASK-5', { base: 'not a url' })).toEqual({ kind: 'ignore' });
	});
});

describe('planReadonlyLinkTap: mixed case schemes', () => {
	it.each(['JaVaScRiPt:alert(1)', 'JAVASCRIPT:alert(1)', 'DaTa:text/html,x', 'VBScript:x', 'PAD-ATTACHMENT:abc'])(
		'%j is ignored',
		(href) => {
			expect(plan(href)).toEqual({ kind: 'ignore' });
		}
	);

	it('HTTPS and MailTo are allowed, normalized by the parser', () => {
		expect(plan('HTTPS://Example.COM/Path')).toEqual({ kind: 'external', href: 'https://example.com/Path' });
		expect(plan('HtTp://example.com/')).toEqual({ kind: 'external', href: 'http://example.com/' });
		expect(plan('MailTo:dana@example.com')).toEqual({ kind: 'assign', href: 'mailto:dana@example.com' });
	});
});

describe('planReadonlyLinkTap: whitespace and control characters cannot hide a scheme', () => {
	// The URL parser strips leading and trailing C0 controls and spaces, and
	// removes tab, LF and CR anywhere, so each of these IS a javascript: URL.
	it.each([
		[' javascript:alert(1)'],
		['  \tjavascript:alert(1)'],
		['javascript:alert(1) '],
		[' JaVaScRiPt:alert(1)'],
		['java\tscript:alert(1)'],
		['java\nscript:alert(1)'],
		['java\rscript:alert(1)'],
		['\x01javascript:alert(1)'],
		['\x00javascript:alert(1)'],
		['\x1fjavascript:alert(1)'],
		['\x01\x02 javascript:alert(1)'],
		['jav\tas\ncr\ript:alert(1)'],
		['\u0001java\tscript:alert(1)'],
		[' data:text/html,x'],
		['da\tta:text/html,x'],
		['\x01pad-attachment:abc'],
	])('%j is ignored', (href) => {
		expect(plan(href)).toEqual({ kind: 'ignore' });
	});

	it('the same padding around a legitimate link is stripped, not trusted', () => {
		expect(plan('  https://example.com/a  ')).toEqual({ kind: 'external', href: 'https://example.com/a' });
		expect(plan('\x01https://example.com/a')).toEqual({ kind: 'external', href: 'https://example.com/a' });
		expect(plan('ht\ttps://example.com/a')).toEqual({ kind: 'external', href: 'https://example.com/a' });
		expect(plan(' /alice/myws/tasks/TASK-5')).toEqual({ kind: 'pane', href: '/alice/myws/tasks/TASK-5' });
		expect(plan('/alice/myws/ta\tsks/TASK-5')).toEqual({ kind: 'pane', href: '/alice/myws/tasks/TASK-5' });
	});

	it('a scheme-looking prefix inside a path is just a path', () => {
		expect(plan('/javascript:alert(1)')).toEqual({ kind: 'goto', href: '/javascript:alert(1)' });
	});

	it('a script in a query or fragment of an http link changes nothing', () => {
		expect(plan('https://example.com/?u=javascript:alert(1)')).toEqual({
			kind: 'external',
			href: 'https://example.com/?u=javascript:alert(1)',
		});
	});
});

describe('planReadonlyLinkTap: modifiers', () => {
	it('a modifier-click is passthrough for every allowed destination', () => {
		for (const e of [
			{ ...tap, ctrlKey: true },
			{ ...tap, metaKey: true },
			{ ...tap, shiftKey: true },
			{ ...tap, altKey: true },
			{ ...tap, button: 1 },
		]) {
			expect(plan('/alice/myws/tasks/TASK-5', {}, e)).toEqual({ kind: 'passthrough' });
			expect(plan('https://example.com/', {}, e)).toEqual({ kind: 'passthrough' });
			expect(plan('mailto:dana@example.com', {}, e)).toEqual({ kind: 'passthrough' });
		}
	});

	it('a modifier does not unlock a scheme that is not on the list', () => {
		const e = { ...tap, ctrlKey: true };
		expect(plan('javascript:alert(1)', {}, e)).toEqual({ kind: 'ignore' });
		expect(plan(' java\tscript:alert(1)', {}, e)).toEqual({ kind: 'ignore' });
		expect(plan('//evil.example', {}, e)).toEqual({ kind: 'passthrough' });
	});
});

describe('planReadonlyLinkTap: a same-origin path that starts with two slashes is never a route', () => {
	// The parser keeps a leading `//` in the PATH of a same-origin URL when the
	// author writes an empty segment (`https://page//host/x`) or one that
	// normalises away (`/.//host/x`). Handed to location.assign as a bare path it
	// is a protocol-relative URL: a same-tab navigation to `host`.
	it.each([
		['https://pad.example//evil.example/x', '//evil.example/x'],
		['/.//evil.example/x', '//evil.example/x'],
		['/./\\evil.example/x', '//evil.example/x'],
		['/..//evil.example/x', '//evil.example/x'],
		['/a/..//evil.example/x', '//evil.example/x'],
		['/%2e//evil.example/x', '//evil.example/x'],
		['/%2E%2E//evil.example/x', '//evil.example/x'],
		['https://pad.example/\\evil.example/x', '//evil.example/x'],
		['https://pad.example/\\\\evil.example/x', '///evil.example/x'],
		['//pad.example//evil.example/x', '//evil.example/x'],
		['https://pad.example//evil.example/x?q=1#h', '//evil.example/x'],
	])('%j parses to a same-origin path %j and is ignored', (href, parsedPath) => {
		// Pin what the parser yields, so the case stays an adversarial one.
		const parsed = new URL(href, BASE);
		expect(parsed.origin).toBe(new URL(BASE).origin);
		expect(parsed.pathname).toBe(parsedPath);
		expect(plan(href)).toEqual({ kind: 'ignore' });
		expect(plan(href, { hasOnOpenTarget: false })).toEqual({ kind: 'ignore' });
	});

	it('the same shape in front of the resolver prefix is ignored, not assigned', () => {
		expect(plan('/.//-/r/abc123')).toEqual({ kind: 'ignore' });
		expect(plan('https://pad.example//-/r/abc123')).toEqual({ kind: 'ignore' });
	});

	it('an encoded slash is not a slash: the parser leaves it in a one-slash path, which stays on this origin', () => {
		// `%2F` is not decoded by the parser, and a browser does not read it as a
		// separator, so the path is `/%2F/evil.example/x`: one leading slash, then a
		// segment named `%2F`. It is an ordinary app route (goto), never another host.
		const parsed = new URL('/%2F/evil.example/x', BASE);
		expect(parsed.origin).toBe(new URL(BASE).origin);
		expect(parsed.pathname).toBe('/%2F/evil.example/x');
		const p = plan('/%2F/evil.example/x');
		expect(p).toEqual({ kind: 'goto', href: '/%2F/evil.example/x' });
		expect(new URL((p as { href: string }).href, BASE).origin).toBe(new URL(BASE).origin);
	});

	it('a modifier-click on a double-slash path is still not a plan to open it', () => {
		const e = { ...tap, ctrlKey: true };
		expect(plan('/.//evil.example/x', {}, e)).toEqual({ kind: 'ignore' });
	});
});

describe('planReadonlyLinkTap: assign is only ever the resolver or mailto', () => {
	it('a real resolver link is assigned, with its query and hash', () => {
		expect(plan('/-/r/abc123')).toEqual({ kind: 'assign', href: '/-/r/abc123' });
		expect(plan('/-/r/otherws/TASK-5')).toEqual({ kind: 'assign', href: '/-/r/otherws/TASK-5' });
		expect(plan('/-/r/otherws/TASK-5?x=1#top')).toEqual({ kind: 'assign', href: '/-/r/otherws/TASK-5?x=1#top' });
		expect(plan('https://pad.example/-/r/otherws/TASK-5')).toEqual({ kind: 'assign', href: '/-/r/otherws/TASK-5' });
	});

	it('the resolver link needs no pane host to be assigned', () => {
		expect(plan('/-/r/otherws/TASK-5', { hasOnOpenTarget: false })).toEqual({
			kind: 'assign',
			href: '/-/r/otherws/TASK-5',
		});
	});

	it('a modifier-click on a resolver link is passthrough', () => {
		expect(plan('/-/r/otherws/TASK-5', {}, { ...tap, metaKey: true })).toEqual({ kind: 'passthrough' });
	});

	// Every input the table above uses, plus the adversarial shapes, on pages of
	// several origins, with and without a pane host.
	const ADVERSARIAL = [
		'https://pad.example//evil.example/x',
		'/.//evil.example/x',
		'/./\\evil.example/x',
		'/..//evil.example/x',
		'/%2F/evil.example/x',
		'/%2f/evil.example/x',
		'//evil.example/x',
		'/\\evil.example/x',
		'\\\\evil.example/x',
		'/.//-/r/abc',
		'//evil.example/-/r/abc',
		'/\\evil.example/-/r/abc',
		'https://pad.example//evil.example/-/r/abc',
		'/-/r/abc',
		'/-/r//evil.example/x',
		'/-/r/..//evil.example/x',
		'/-//r/abc',
		'mailto:dana@example.com',
		'https://evil.example/x',
		'#frag',
		'?q=1',
	];

	it('no plan of kind assign ever resolves to another origin, across every case asked in this file', () => {
		for (const base of [BASE, 'http://pad.example/ws', 'https://pad.example:8443/a/b', 'https://other.test/']) {
			for (const hasOnOpenTarget of [true, false]) {
				for (const href of ADVERSARIAL) plan(href, { base, hasOnOpenTarget });
			}
		}

		const assigned = emitted.filter((c) => c.plan.kind === 'assign');
		// The table has resolver links and mailto in it: the loop is not vacuous.
		expect(assigned.length).toBeGreaterThan(20);
		expect(assigned.some((c) => (c.plan as { href: string }).href.startsWith('/-/r/'))).toBe(true);
		expect(assigned.some((c) => (c.plan as { href: string }).href.startsWith('mailto:'))).toBe(true);

		for (const { href: input, base, plan: p } of emitted) {
			if (p.kind !== 'assign') continue;
			const target = (p as { href: string }).href;
			if (target.startsWith('mailto:')) continue;
			const where = JSON.stringify({ input, base, target });
			// Resolved on the page it was asked on, it stays on that origin ...
			expect(new URL(target, base).origin, where).toBe(new URL(base).origin);
			// ... it is a path with ONE leading slash, so it cannot be read as a
			// protocol-relative URL by anything that is not the URL parser ...
			expect(target, where).toMatch(/^\/(?![/\\])/);
			// ... and it is the resolver, the only thing assign is for.
			expect(target.startsWith('/-/r/'), where).toBe(true);
		}
	});

	it('no goto or pane plan is a protocol-relative path either', () => {
		for (const { href: input, base, plan: p } of emitted) {
			if (p.kind !== 'goto' && p.kind !== 'pane') continue;
			const target = (p as { href: string }).href;
			const where = JSON.stringify({ input, base, target });
			expect(new URL(target, base).origin, where).toBe(new URL(base).origin);
			expect(target, where).toMatch(/^\/(?![/\\])/);
		}
	});
});
