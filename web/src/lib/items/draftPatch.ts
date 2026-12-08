// A kept draft's own changes as anchored patch edits (TASK-3607, PLAN-3578).
// The draft was edited from `base`; when the item has moved on since, restore
// sends only the base→draft changes through the patch endpoint, so a
// collaborator's newer version of the rest of the body is kept.
//
// Each edit is one changed run of lines plus `context` unchanged lines either
// side, quoted verbatim from `base`. The server applies edits in order and
// refuses one whose old text is missing or occurs more than once in the body
// as it stands then (internal/bodypatch). The same check is run here against
// `base`, widening the context until every anchor is unique; if none works
// within MAX_CONTEXT, there is nothing safe to send and restore falls back.

import { diffChars, diffLines, type ChangeObject } from 'diff';
import type { RefusedRawDraft } from './refusedRawDraft';

export interface DraftEdit {
	old: string;
	new: string;
}

/** Mirrors internal/bodypatch.MaxEdits. */
export const MAX_DRAFT_EDITS = 100;
/** The widest context tried before giving up. */
export const MAX_CONTEXT = 8;

/** Split into lines that keep their terminating newline. */
function lines(text: string): string[] {
	if (text === '') return [];
	const out = text.split(/(?<=\n)/);
	return out;
}

interface Run {
	equal: boolean;
	old: string[];
	new: string[];
}

function runs(base: string, draft: string): Run[] {
	const out: Run[] = [];
	for (const c of diffLines(base, draft)) {
		const ls = lines(c.value);
		const last = out[out.length - 1];
		if (c.added || c.removed) {
			const run = last && !last.equal ? last : { equal: false, old: [], new: [] };
			if (run !== last) out.push(run);
			if (c.added) run.new.push(...ls);
			else run.old.push(...ls);
		} else {
			out.push({ equal: true, old: ls, new: ls });
		}
	}
	return out;
}

function occurrences(body: string, needle: string): number {
	let n = 0;
	for (let at = body.indexOf(needle); at !== -1; at = body.indexOf(needle, at + 1)) n++;
	return n;
}

function editsWithContext(rs: Run[], context: number): DraftEdit[] {
	const edits: DraftEdit[] = [];
	let i = 0;
	while (i < rs.length) {
		if (rs[i].equal) {
			i++;
			continue;
		}
		// Leading context from the equal run before, then changed runs merged
		// while the equal run between them is short enough to be shared context.
		const before = i > 0 ? rs[i - 1].old.slice(-context) : [];
		const old = [...before];
		const neu = [...before];
		let j = i;
		for (;;) {
			old.push(...rs[j].old);
			neu.push(...rs[j].new);
			const gap = rs[j + 1];
			if (gap && gap.equal && rs[j + 2] && gap.old.length <= 2 * context) {
				old.push(...gap.old);
				neu.push(...gap.old);
				j += 2;
				continue;
			}
			if (gap && gap.equal) {
				const after = gap.old.slice(0, context);
				old.push(...after);
				neu.push(...after);
			}
			break;
		}
		edits.push({ old: old.join(''), new: neu.join('') });
		i = j + 1;
	}
	return edits;
}

/** Apply edits as the server would; null if an anchor is missing or ambiguous. */
export function applyDraftEdits(body: string, edits: DraftEdit[]): string | null {
	let cur = body;
	for (const e of edits) {
		if (e.old === '' || occurrences(cur, e.old) !== 1) return null;
		const at = cur.indexOf(e.old);
		cur = cur.slice(0, at) + e.new + cur.slice(at + e.old.length);
	}
	return cur;
}

/**
 * The base→draft changes as anchored edits, or null when they cannot be
 * anchored: an empty base (nothing to quote), more than MAX_DRAFT_EDITS
 * hunks, or an anchor that stays ambiguous at MAX_CONTEXT. Returns [] when
 * the draft equals the base.
 */
export function draftEdits(base: string, draft: string): DraftEdit[] | null {
	if (base === draft) return [];
	if (base === '') return null;
	const rs = runs(base, draft);
	for (let context = 1; context <= MAX_CONTEXT; context++) {
		const edits = editsWithContext(rs, context);
		if (edits.length > MAX_DRAFT_EDITS) continue;
		if (applyDraftEdits(base, edits) === draft) return edits;
	}
	return null;
}

/** The bound on each character diff: past it, or past the time limit, the restore is a conflict, never a hang. */
const RECONCILE_DIFF = { maxEditLength: 10000, timeout: 200 };

/** Insertions plus deletions, in tokens (code points). */
function editDistance(parts: ChangeObject<string>[]): number {
	let n = 0;
	for (const p of parts) if (p.added || p.removed) n += p.count;
	return n;
}

/** A cut at `at` that does not split a surrogate pair. */
function safeCut(text: string, at: number): number {
	const c = text.charCodeAt(at - 1);
	return at > 0 && c >= 0xd800 && c <= 0xdbff ? at - 1 : at;
}

/**
 * The edits that take the live body `live` to the draft, when a kept draft's
 * base `base` is stale (TASK-3855), or null for a conflict.
 *
 * A stale base means the server may hold text the base lacks, and an anchor
 * is a substring, so base-to-draft edits could send that text again. The edits
 * are therefore computed against the live body, and only when everything it
 * holds beyond the base is a step the draft itself takes: the live body lies
 * on a minimal edit path from base to draft (its distance from the base plus
 * its distance to the draft equals the base-to-draft distance). That is the
 * user's own text, partly landed. Anything else (a collaborator's insertion,
 * which could be text the user deleted; text the server deleted that the
 * draft keeps) is a conflict, since without per-character provenance the two
 * cannot be told apart. The result applies to `live` to give exactly `draft`
 * (draftEdits verifies it).
 */
export function reconcileEdits(base: string, draft: string, live: string): DraftEdit[] | null {
	if (live === draft) return [];
	// The longest prefix common to all three, then the longest common suffix of the rest.
	let pre = 0;
	const minLen = Math.min(base.length, draft.length, live.length);
	while (pre < minLen && base[pre] === draft[pre] && base[pre] === live[pre]) pre++;
	pre = safeCut(base, pre);
	let suf = 0;
	const minRest = minLen - pre;
	while (
		suf < minRest &&
		base[base.length - 1 - suf] === draft[draft.length - 1 - suf] &&
		base[base.length - 1 - suf] === live[live.length - 1 - suf]
	)
		suf++;
	// A suffix that starts on the low half of a surrogate pair gives that half
	// back to the middles: the high half before it was not compared across the
	// three, so the suffix must not grow over it.
	if (suf > 0 && safeCut(base, base.length - suf) !== base.length - suf) suf--;
	const b = base.slice(pre, base.length - suf);
	const d = draft.slice(pre, draft.length - suf);
	const s = live.slice(pre, live.length - suf);

	const bs = diffChars(b, s, RECONCILE_DIFF);
	const sd = diffChars(s, d, RECONCILE_DIFF);
	const bd = diffChars(b, d, RECONCILE_DIFF);
	if (!bs || !sd || !bd) return null;

	// Betweenness: every change the server holds is one the draft makes, nothing
	// it inserted is deleted again, and nothing it deleted comes back.
	if (editDistance(bs) + editDistance(sd) !== editDistance(bd)) return null;

	// No split run: the server's inserted runs, as ranges of the live middle.
	const runs: [number, number][] = [];
	let at = 0;
	for (const p of bs) {
		if (p.removed) continue;
		if (p.added) runs.push([at, at + p.value.length]);
		at += p.value.length;
	}
	// A draft insertion strictly inside a server run, or a deletion of any of
	// it, interleaves the user's text with text the server holds: a conflict.
	// Both boundaries are absorbed, and the result is exactly the draft:
	// - after the run: the server run is a contiguous prefix of the user's
	//   insert at that spot ('A' / 'A U1 U2' over 'A U1'). This is the user's
	//   own text partly landed, or a collaborator's identical text, which
	//   nothing here can tell apart (accepted);
	// - before the run: a user insert right before it ('A.' / 'AYZ.' over
	//   'AZ.').
	// Where the character diff could align an insert either at a boundary or
	// inside the run (text repeating the run's first characters), it may pick
	// the inside, and the restore is then a conflict: the safe side.
	at = 0;
	for (const p of sd) {
		if (p.added) {
			const q = at;
			if (runs.some(([lo, hi]) => lo < q && q < hi)) return null;
			continue;
		}
		const end = at + p.value.length;
		if (p.removed && runs.some(([lo, hi]) => lo < end && at < hi)) return null;
		at = end;
	}

	return draftEdits(live, draft);
}

/**
 * The edits a kept draft's restore sends (BUG-3850, TASK-3855). A fresh base:
 * its own base-to-draft edits, `live` unused. A stale base (one a remote
 * update or this tab's own send outran, or the row with no confirmed
 * snapshot) may be behind text the server holds, and an anchor is a
 * substring, so a patch from it would send that text again and report
 * success ('A' → 'A C U' over a stored 'A C' gives 'A C U C'). With the live
 * body read from the open editor, reconcileEdits sends only what it lacks;
 * without one there are none, and the caller shows the conflict notice.
 */
export function restoreEdits(
	d: { markdown: string; baseBody: string; baseStale?: true },
	live?: string | null,
): DraftEdit[] | null {
	if (!d.baseStale) return draftEdits(d.baseBody, d.markdown);
	return live == null ? null : reconcileEdits(d.baseBody, d.markdown, live);
}

/**
 * Whether restoring `d` reads the live body (TASK-3855): a rich crash draft
 * whose base is stale, on the patch path. The restore then waits for the
 * synced editor like a fresh one does, and reconciles against its document.
 * Only the rich crash keeper's drafts (they carry `keeper`): a one-shot draft
 * (keepOneShotDraft) can hold raw-editor text whose form differs from the
 * editor's, and keeps offering Copy only at a newer seq.
 */
export function restoreReadsLive(d: RefusedRawDraft, seq: number): boolean {
	return d.baseStale === true && d.patchOnly === true && typeof d.keeper === 'string' && d.keeper !== '' && draftAppliesAsPatch(d, seq);
}

function splitKeepEnd(text: string): string[] {
	return text === '' ? [] : text.split(/(?<=\n)/);
}

const HUNK = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@$/;
const NO_NEWLINE = '\\ No newline at end of file';

interface Hunk {
	oldStart: number;
	oldCount: number;
	before: string[];
	after: string[];
}

/** The hunks of an internal/diff.Unified answer, newline-exact; null when it does not parse. */
function parseUnified(diff: string): Hunk[] | null {
	const ls = diff.split('\n');
	if (ls[0] !== '--- before' || ls[1] !== '+++ after' || ls[ls.length - 1] !== '') return null;
	const hunks: Hunk[] = [];
	let i = 2;
	while (i < ls.length - 1) {
		const m = HUNK.exec(ls[i]);
		if (!m) return null;
		const h: Hunk = { oldStart: Number(m[1]), oldCount: m[2] === undefined ? 1 : Number(m[2]), before: [], after: [] };
		const newCount = m[4] === undefined ? 1 : Number(m[4]);
		i++;
		while (i < ls.length - 1 && !ls[i].startsWith('@@')) {
			const l = ls[i];
			if (l === NO_NEWLINE) return null;
			const text = l.slice(1);
			const noNewline = ls[i + 1] === NO_NEWLINE;
			const line = noNewline ? text : text + '\n';
			if (l[0] === ' ') {
				h.before.push(line);
				h.after.push(line);
			} else if (l[0] === '-') h.before.push(line);
			else if (l[0] === '+') h.after.push(line);
			else return null;
			i += noNewline ? 2 : 1;
		}
		if (h.before.length !== h.oldCount || h.after.length !== newCount) return null;
		hunks.push(h);
	}
	return hunks.length > 0 ? hunks : null;
}

/**
 * Whether a patch answer's diff is exactly the change from the body read
 * before the send to the draft (TASK-3855): it parses, every hunk's before
 * side is the read's text at the lines it names, and applying the hunks to
 * the read gives the draft. False when another change moved the region the
 * patch touched (or shifted its line numbers) between the read and the apply,
 * or the answer is a replay of an earlier attempt. A change elsewhere, past
 * the hunks' context, does not show in the diff: it is another writer's text,
 * merged as usual, and the user's own edits are still checked.
 */
export function patchMatchesRead(diff: string | undefined | null, live: string, draft: string): boolean {
	if (typeof diff !== 'string' || diff === '') return false;
	const hunks = parseUnified(diff);
	if (!hunks) return false;
	const src = splitKeepEnd(live);
	const out: string[] = [];
	let next = 0;
	for (const h of hunks) {
		// A zero-count range starts at the line before it.
		const start = h.oldCount === 0 ? h.oldStart : h.oldStart - 1;
		if (start < next || start + h.oldCount > src.length) return false;
		out.push(...src.slice(next, start));
		for (let k = 0; k < h.oldCount; k++) if (src[start + k] !== h.before[k]) return false;
		out.push(...h.after);
		next = start + h.oldCount;
	}
	out.push(...src.slice(next));
	return out.join('') === draft;
}

/**
 * A live-read restore's outcome (TASK-3855): 'clean' when the answer's diff
 * is exactly read-to-draft, so the draft can be cleared; 'mismatch' when the
 * item changed at the same moment (or the answer cannot show otherwise). The
 * patch has landed either way. The answer's rebased and applied_pending_flush
 * flags do not decide it: on this path they are always set.
 */
export function restoreOutcome(res: { diff?: string | null }, live: string, draft: string): 'clean' | 'mismatch' {
	return patchMatchesRead(res.diff, live, draft) ? 'clean' : 'mismatch';
}

/**
 * Whether a kept draft restores by anchored patch rather than replacing the
 * whole body (TASK-3607, BUG-3854). Rich crash drafts set `patchOnly`:
 * - `seq > baseSeq`: always stays on the patch path;
 * - `seq == baseSeq` (not greater) with a fresh base whose edits can be
 *   anchored (`draftEdits !== null`): restores by anchored patch;
 * - `seq == baseSeq` (not greater) with a stale base or edits that cannot be
 *   anchored (empty base, too many hunks, or ambiguous anchor): falls back to
 *   whole-body replacement behind an explicit warning.
 */
export function draftAppliesAsPatch(d: RefusedRawDraft, seq: number): d is RefusedRawDraft & { baseSeq: number; baseBody: string } {
	return d.baseSeq !== undefined && d.baseBody !== undefined && (seq > d.baseSeq || (d.patchOnly === true && d.baseStale !== true && draftEdits(d.baseBody, d.markdown) !== null));
}

/**
 * Whether a whole-body restore of `d` may replace changes made elsewhere
 * (BUG-3854, BUG-4994): false when restore goes by anchored patch; true for
 * any patchOnly draft falling back to whole-body restore or any draft missing
 * a base (baseSeq or baseBody absent).
 */
export function restoreMayReplaceElsewhere(d: RefusedRawDraft, seq: number): boolean {
	if (draftAppliesAsPatch(d, seq)) return false;
	return d.patchOnly === true || d.baseSeq === undefined || d.baseBody === undefined;
}
