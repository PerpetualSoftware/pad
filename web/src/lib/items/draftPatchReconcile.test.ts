// TASK-3855: a crash draft whose base went stale restores against the live
// body when that body lies on a minimal edit path from the base to the draft
// (everything the server holds beyond the base is the user's own text that
// already landed); anything else is a conflict. And the patch answer is
// checked against the body read before it was sent.
import { describe, it, expect } from 'vitest';
import {
	reconcileEdits,
	restoreEdits,
	restoreReadsLive,
	patchMatchesRead,
	restoreOutcome,
	applyDraftEdits,
	draftEdits,
} from './draftPatch';

/** The body the restore would leave on the server, or null for a conflict. */
function restored(base: string, draft: string, live: string): string | null {
	const edits = reconcileEdits(base, draft, live);
	return edits === null ? null : applyDraftEdits(live, edits);
}

describe('reconcileEdits (TASK-3855)', () => {
	it.each([
		['own text partly landed on the last line', 'p1\n\nA', 'p1\n\nA U1 U2', 'p1\n\nA U1', 'p1\n\nA U1 U2'],
		['an applier patch landed, then typing', 'p1\n\nA', 'p1\n\nA X U', 'p1\n\nA X', 'p1\n\nA X U'],
		['own new paragraphs, the first landed', 'p1\n\nA', 'p1\n\nA\n\nU1\n\nU2', 'p1\n\nA\n\nU1', 'p1\n\nA\n\nU1\n\nU2'],
		['a remote append, then typing', 'A', 'A C U', 'A C', 'A C U'],
		['own text partly landed mid-document', 'p1\n\nA\n\np3', 'p1\n\nA U1 U2\n\np3', 'p1\n\nA U1\n\np3', 'p1\n\nA U1 U2\n\np3'],
	])('acceptance: %s', (_name, base, draft, live, want) => {
		const edits = reconcileEdits(base, draft, live);
		expect(edits).not.toBeNull();
		expect(edits!.length).toBeGreaterThan(0);
		expect(applyDraftEdits(live, edits!)).toBe(want);
		// The premise: the base-to-draft patch would duplicate what landed.
		const plain = draftEdits(base, draft)!;
		expect(applyDraftEdits(live, plain)).not.toBe(want);
	});

	it('the server holds text the draft deleted (absent from the base too): conflict, never resurrected or dropped', () => {
		expect(reconcileEdits('p1\n\nA', 'p1\n\nA', 'p1\n\nA X')).toBeNull();
	});

	it('the server holds other text where the draft added its own: conflict', () => {
		expect(reconcileEdits('p1\n\nA', 'p1\n\nA U', 'p1\n\nA X')).toBeNull();
	});

	it('text in the base, deleted in the draft and still on the server is deleted (it is on the path)', () => {
		expect(restored('p1\n\nOld\n\nA', 'p1\n\nA U', 'p1\n\nOld\n\nA U')).toBe('p1\n\nA U');
	});

	it('the server deleted text the draft keeps: conflict', () => {
		expect(reconcileEdits('p1\n\nA', 'p1\n\nA U', 'p1')).toBeNull();
	});

	it('a collaborator edit elsewhere: conflict', () => {
		expect(reconcileEdits('p1\n\nA', 'p1\n\nA U', 'p1 Z\n\nA')).toBeNull();
	});

	it('the server already holds the draft: nothing to send', () => {
		expect(reconcileEdits('p1\n\nA', 'p1\n\nA U1 U2', 'p1\n\nA U1 U2')).toEqual([]);
	});

	it('the server still holds the base: the plain base-to-draft patch, anchored on the live body', () => {
		expect(restored('p1\n\nA', 'p1\n\nA U', 'p1\n\nA')).toBe('p1\n\nA U');
	});

	it('a collaborator run split by the draft: conflict', () => {
		expect(reconcileEdits('A', 'A hello', 'A helo')).toBeNull();
	});

	it('a collaborator insert that is a prefix of the draft insert at the same spot is absorbed', () => {
		expect(restored('A', 'A U1 U2', 'A U1')).toBe('A U1 U2');
	});

	it('a draft insert right before a collaborator run is absorbed', () => {
		expect(restored('p1\n\nA.', 'p1\n\nAYZ.', 'p1\n\nAZ.')).toBe('p1\n\nAYZ.');
	});

	it('an empty base: works when the live body lies on the path', () => {
		expect(restored('', 'A U', 'A')).toBe('A U');
	});

	it('an empty live body: conflict (nothing to anchor on)', () => {
		expect(reconcileEdits('A', 'A U', '')).toBeNull();
	});

	it('a trailing newline the row form adds, mirrored in the live body and the draft, cancels', () => {
		expect(restored('A\n', 'A U1 U2', 'A U1')).toBe('A U1 U2');
	});

	it('a change inside a long run of repeated lines: conflict (no unique anchor)', () => {
		const tall = (n: number) => Array(n).fill('x').join('\n') + '\n';
		expect(reconcileEdits(tall(40), tall(42), tall(41))).toBeNull();
	});

	it('characters outside the basic plane count as one token each', () => {
		expect(restored('A', 'A \u{1F600} U', 'A \u{1F600}')).toBe('A \u{1F600} U');
	});

	it('pairs sharing only their low surrogate are not a common suffix: a collaborator change there is a conflict', () => {
		// U+1F200, U+1F600 and U+1FA00 all end in the low surrogate DE00.
		expect(reconcileEdits('\u{1F200}', '\u{1F600}', '\u{1FA00}')).toBeNull();
		expect(reconcileEdits('x\u{1F200}', 'x\u{1F600}', 'x\u{1FA00}')).toBeNull();
	});

	it('a difference too large to diff within the bound: conflict, not a hang', () => {
		const base = 'p\n' + 'x'.repeat(6000);
		const draft = 'p\n' + 'y'.repeat(6000);
		expect(reconcileEdits(base, draft, base)).toBeNull();
	});
});

// A deterministic generated check: whenever reconcileEdits answers, the answer
// gives exactly the draft, and every live body off a minimal base-to-draft
// path is a conflict.
function mulberry32(seed: number): () => number {
	let a = seed >>> 0;
	return () => {
		a = (a + 0x6d2b79f5) >>> 0;
		let t = a;
		t = Math.imul(t ^ (t >>> 15), t | 1);
		t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
		return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
	};
}

const ALPHABET = 'ab \n';

function lcsTable(a: string, b: string): number[][] {
	const t = Array.from({ length: a.length + 1 }, () => new Array<number>(b.length + 1).fill(0));
	for (let i = a.length - 1; i >= 0; i--) {
		for (let j = b.length - 1; j >= 0; j--) {
			t[i][j] = a[i] === b[j] ? t[i + 1][j + 1] + 1 : Math.max(t[i + 1][j], t[i][j + 1]);
		}
	}
	return t;
}

/** Insert/delete edit distance, by the LCS. */
function dist(a: string, b: string): number {
	return a.length + b.length - 2 * lcsTable(a, b)[0][0];
}

function onPath(base: string, draft: string, live: string): boolean {
	return dist(base, live) + dist(live, draft) === dist(base, draft);
}

/** A live body on a minimal path: some of the deletions and insertions of one LCS alignment applied. */
function pathPoint(base: string, draft: string, rnd: () => number): string {
	const t = lcsTable(base, draft);
	let i = 0;
	let j = 0;
	let out = '';
	while (i < base.length || j < draft.length) {
		if (i < base.length && j < draft.length && base[i] === draft[j] && t[i][j] === t[i + 1][j + 1] + 1) {
			out += base[i];
			i++;
			j++;
		} else if (j < draft.length && (i === base.length || t[i][j + 1] >= t[i + 1][j])) {
			if (rnd() < 0.5) out += draft[j];
			j++;
		} else {
			if (rnd() < 0.5) out += base[i];
			i++;
		}
	}
	return out;
}

function randomText(rnd: () => number): string {
	const n = Math.floor(rnd() * 17);
	let s = '';
	for (let k = 0; k < n; k++) s += ALPHABET[Math.floor(rnd() * ALPHABET.length)];
	return s;
}

function offPathPoint(base: string, draft: string, rnd: () => number): string | null {
	for (let tries = 0; tries < 20; tries++) {
		let s = pathPoint(base, draft, rnd);
		const at = Math.floor(rnd() * (s.length + 1));
		const ch = ALPHABET[Math.floor(rnd() * ALPHABET.length)];
		const op = rnd();
		if (op < 0.4 || s.length === 0) s = s.slice(0, at) + ch + s.slice(at);
		else if (op < 0.7) s = s.slice(0, Math.min(at, s.length - 1)) + s.slice(Math.min(at, s.length - 1) + 1);
		else s = randomText(rnd);
		if (!onPath(base, draft, s)) return s;
	}
	return null;
}

describe('reconcileEdits, generated (TASK-3855)', () => {
	it('edits back always give the draft exactly; every live body off the path is a conflict', () => {
		const rnd = mulberry32(3855);
		const N = 2000;
		let onAnswered = 0;
		let offChecked = 0;
		for (let n = 0; n < N; n++) {
			const base = randomText(rnd);
			const draft = randomText(rnd);
			const wantOn = n % 2 === 0;
			const live = wantOn ? pathPoint(base, draft, rnd) : offPathPoint(base, draft, rnd);
			if (live === null) continue;
			const label = JSON.stringify({ base, draft, live });
			expect(onPath(base, draft, live), `oracle: ${label}`).toBe(wantOn);
			const edits = reconcileEdits(base, draft, live);
			if (!wantOn) {
				offChecked++;
				expect(edits, `off the path: ${label}`).toBeNull();
				continue;
			}
			if (edits !== null) {
				onAnswered++;
				expect(applyDraftEdits(live, edits), `on the path: ${label}`).toBe(draft);
			}
		}
		// Not vacuous: both halves are exercised.
		expect(offChecked).toBeGreaterThan(N / 4);
		expect(onAnswered).toBeGreaterThan(N / 20);
	});
});

describe('restoreEdits with a live body (TASK-3855)', () => {
	it('a stale base with a live body reconciles against it', () => {
		const d = { markdown: 'p1\n\nA U1 U2', baseBody: 'p1\n\nA', baseStale: true as const };
		expect(restoreEdits(d, 'p1\n\nA U1')).toEqual(reconcileEdits(d.baseBody, d.markdown, 'p1\n\nA U1'));
		expect(applyDraftEdits('p1\n\nA U1', restoreEdits(d, 'p1\n\nA U1')!)).toBe('p1\n\nA U1 U2');
	});
	it('a stale base with no live body stays a conflict', () => {
		const d = { markdown: 'p1\n\nA U1 U2', baseBody: 'p1\n\nA', baseStale: true as const };
		expect(restoreEdits(d)).toBeNull();
		expect(restoreEdits(d, null)).toBeNull();
	});
	it('a fresh base ignores the live body', () => {
		const d = { markdown: 'A C U', baseBody: 'A C' };
		expect(restoreEdits(d, 'something else')).toEqual(draftEdits('A C', 'A C U'));
	});
});

describe('restoreReadsLive (TASK-3855)', () => {
	const d = { markdown: 'p1\n\nA U', savedAt: 1, baseSeq: 3, baseBody: 'p1\n\nA', keeper: 'k1' };
	it('a stale rich draft the item moved on from reads the live body', () => {
		expect(restoreReadsLive({ ...d, baseStale: true, patchOnly: true }, 4)).toBe(true);
	});
	it('not at an unchanged seq (the whole-body path), not without patchOnly, not for a fresh base', () => {
		expect(restoreReadsLive({ ...d, baseStale: true, patchOnly: true }, 3)).toBe(false);
		expect(restoreReadsLive({ ...d, baseStale: true }, 4)).toBe(false);
		expect(restoreReadsLive({ ...d, patchOnly: true }, 4)).toBe(false);
	});
	it('not for a one-shot draft (no crash keeper): it keeps offering Copy only at a newer seq', () => {
		const { keeper: _k, ...oneShot } = d;
		expect(restoreReadsLive({ ...oneShot, baseStale: true, patchOnly: true }, 4)).toBe(false);
		expect(restoreReadsLive({ ...oneShot, baseStale: true, patchOnly: true, keeper: '' }, 4)).toBe(false);
	});
});

// Bodies as internal/diff.Unified renders them (context 3; a line without a
// final newline is followed by the backslash marker).
const LIVE = 'p1\n\nA U1';
const DRAFT = 'p1\n\nA U1 U2';
const DIFF = '--- before\n+++ after\n@@ -1,3 +1,3 @@\n p1\n \n-A U1\n\\ No newline at end of file\n+A U1 U2\n\\ No newline at end of file\n';
const answer = (over: Record<string, unknown>) => ({ ref: 'TASK-1', seq: 5, patch_id: 'p', rebased: false, diff: DIFF, ...over });

describe('patchMatchesRead and restoreOutcome (TASK-3855)', () => {
	it('a plain answer whose diff is live to draft: clean', () => {
		expect(patchMatchesRead(DIFF, LIVE, DRAFT)).toBe(true);
		expect(restoreOutcome(answer({}), LIVE, DRAFT)).toBe('clean');
	});
	it('applied_pending_flush with a matching diff: clean', () => {
		expect(restoreOutcome(answer({ content_state: 'applied_pending_flush' }), LIVE, DRAFT)).toBe('clean');
	});
	it('rebased with a matching diff: clean', () => {
		expect(restoreOutcome(answer({ rebased: true, applied_over_seq: 4 }), LIVE, DRAFT)).toBe('clean');
	});
	it('rebased and applied_pending_flush together with a matching diff: clean, so the draft is cleared', () => {
		expect(restoreOutcome(answer({ rebased: true, content_state: 'applied_pending_flush' }), LIVE, DRAFT)).toBe('clean');
	});
	it('an empty or missing diff: mismatch', () => {
		expect(restoreOutcome(answer({ diff: '' }), LIVE, DRAFT)).toBe('mismatch');
		expect(restoreOutcome(answer({ diff: undefined }), LIVE, DRAFT)).toBe('mismatch');
	});
	it('an unparsable diff: mismatch', () => {
		expect(restoreOutcome(answer({ diff: 'not a diff' }), LIVE, DRAFT)).toBe('mismatch');
		expect(restoreOutcome(answer({ diff: '--- before\n+++ after\n@@ -1,3 +1,3 @@\n p1\n' }), LIVE, DRAFT)).toBe('mismatch');
		expect(restoreOutcome(answer({ diff: '--- before\n+++ after\n@@ -x +1 @@\n p1\n' }), LIVE, DRAFT)).toBe('mismatch');
	});
	it('the before side differs from the read (text landed between read and apply): mismatch', () => {
		const raced = '--- before\n+++ after\n@@ -1,3 +1,3 @@\n p1\n \n-A U1 U2\n\\ No newline at end of file\n+A U1 U2 U2\n\\ No newline at end of file\n';
		expect(restoreOutcome(answer({ diff: raced }), LIVE, DRAFT)).toBe('mismatch');
	});
	it('the hunk sits at other lines than the read has them: mismatch', () => {
		const shifted = '--- before\n+++ after\n@@ -2,3 +2,3 @@\n p1\n \n-A U1\n\\ No newline at end of file\n+A U1 U2\n\\ No newline at end of file\n';
		expect(restoreOutcome(answer({ diff: shifted }), LIVE, DRAFT)).toBe('mismatch');
	});
	it('a pure-insert hunk (-a,0) inserts after line a', () => {
		const live = 'one\ntwo\n';
		const draft = 'one\nnew\ntwo\n';
		const d = '--- before\n+++ after\n@@ -1,0 +2 @@\n+new\n';
		expect(restoreOutcome(answer({ diff: d }), live, draft)).toBe('clean');
		expect(restoreOutcome(answer({ diff: d }), live, 'one\ntwo\nnew\n')).toBe('mismatch');
	});
	it('the backslash marker is newline-exact: a before line with a newline does not match one without', () => {
		const noMarker = '--- before\n+++ after\n@@ -1,3 +1,3 @@\n p1\n \n-A U1\n+A U1 U2\n\\ No newline at end of file\n';
		expect(restoreOutcome(answer({ diff: noMarker }), LIVE, DRAFT)).toBe('mismatch');
	});
	it('a diff whose after side is not the draft: mismatch', () => {
		const other = '--- before\n+++ after\n@@ -1,3 +1,3 @@\n p1\n \n-A U1\n\\ No newline at end of file\n+A U1 U3\n\\ No newline at end of file\n';
		expect(restoreOutcome(answer({ diff: other }), LIVE, DRAFT)).toBe('mismatch');
	});
	it('a replayed answer to an earlier attempt (its diff was against an older body): mismatch', () => {
		const earlier = '--- before\n+++ after\n@@ -1,3 +1,3 @@\n p1\n \n-A\n\\ No newline at end of file\n+A U1 U2\n\\ No newline at end of file\n';
		expect(restoreOutcome(answer({ diff: earlier }), LIVE, DRAFT)).toBe('mismatch');
	});
});
