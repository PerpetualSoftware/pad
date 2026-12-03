import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { createRawBase, rawCrashDraftBase } from './rawBase';
import { registerCrashDraftKeeper } from './crashDraft';
import { readRefusedRawDraft, offerKeptDraft, type RefusedRawDraft } from './refusedRawDraft';
import { applyDraftEdits, draftAppliesAsPatch, restoreEdits } from './draftPatch';

const stops: (() => void)[] = [];
beforeEach(() => localStorage.clear());
afterEach(() => { for (const stop of stops.splice(0)) stop(); });

function harness() {
	const raw = createRawBase();
	raw.seed(4, 'A');
	const state = { row: { seq: 4, content: 'A' }, markdown: 'A U', atRisk: true };
	const listeners = new Set<() => void>();
	let tick = () => {};
	stops.push(registerCrashDraftKeeper({
		userId: () => 'u', itemId: () => 'i', atRisk: () => state.atRisk,
		snapshot: () => ({ markdown: state.markdown, ...rawCrashDraftBase(raw, state.row) }),
		onSent: (fn) => { listeners.add(fn); return () => { listeners.delete(fn); }; },
	}, (fn) => { tick = fn; return () => {}; }));
	return {
		raw, state, tick: () => tick(), draft: () => readRefusedRawDraft('u', 'i')!,
		send: () => { raw.noteSent(state.markdown); for (const fn of listeners) fn(); },
	};
}

function pair(d: RefusedRawDraft) {
	return { baseSeq: d.baseSeq, baseBody: d.baseBody, baseStale: d.baseStale, patchOnly: d.patchOnly };
}
function restore(d: RefusedRawDraft, seq: number, body: string) {
	if (!draftAppliesAsPatch(d, seq)) return { kind: 'whole', text: d.markdown };
	const edits = restoreEdits(d);
	return edits === null ? { kind: 'conflict' } : { kind: 'patch', text: applyDraftEdits(body, edits) };
}

describe('raw crash draft timelines (BUG-4995)', () => {
	it('send flags the kept draft before a tick; typing stays stale; landed moves to a fresh patch base', () => {
		const h = harness();
		h.tick();
		expect(pair(h.draft())).toEqual({ baseSeq: 4, baseBody: 'A', baseStale: undefined, patchOnly: undefined });
		h.send();
		expect(pair(h.draft())).toEqual({ baseSeq: 4, baseBody: 'A', baseStale: true, patchOnly: undefined });
		h.state.markdown = 'A U V';
		h.tick();
		expect(pair(h.draft())).toEqual({ baseSeq: 4, baseBody: 'A', baseStale: true, patchOnly: undefined });
		h.raw.landed(5, 'A U');
		h.tick();
		expect(pair(h.draft())).toEqual({ baseSeq: 5, baseBody: 'A U', baseStale: undefined, patchOnly: undefined });
		expect(draftAppliesAsPatch(h.draft(), 6)).toBe(true);
		expect(applyDraftEdits('X A U', restoreEdits(h.draft() as RefusedRawDraft & { baseBody: string })!)).toBe('X A U V');
	});
	it('ack while typing M2 records S1/M1: whole at S1, patch at S2 without repeating M1', () => {
		const h = harness();
		h.send();
		h.state.markdown = 'A U V';
		h.raw.landed(5, 'A U');
		h.state.row = { seq: 5, content: 'A' }; // metadata-only adoption
		h.tick();
		expect(pair(h.draft())).toEqual({ baseSeq: 5, baseBody: 'A U', baseStale: undefined, patchOnly: undefined });
		expect(restore(h.draft(), 5, 'A U')).toEqual({ kind: 'whole', text: 'A U V' });
		expect(restore(h.draft(), 6, 'X A U')).toEqual({ kind: 'patch', text: 'X A U V' });
	});
	it('send then deferred SSE then ack records S1/M1, and patches over M1+X', () => {
		const h = harness();
		h.send();
		h.state.markdown = 'A U V';
		const deferred = { seq: 6, content: 'X A U' };
		h.raw.landed(5, 'A U');
		h.state.row = { ...deferred, content: 'A' }; // refreshOwed preserves local body
		h.tick();
		expect(pair(h.draft())).toEqual({ baseSeq: 5, baseBody: 'A U', baseStale: undefined, patchOnly: undefined });
		expect(restore(h.draft(), deferred.seq, deferred.content)).toEqual({ kind: 'patch', text: 'X A U V' });
	});
	it('SSE while typing with nothing sent keeps S0/B0 and patches over B0+X', () => {
		const h = harness();
		h.state.row = { seq: 5, content: 'A' };
		h.raw.noteEdit(5, 'A');
		h.tick();
		expect(pair(h.draft())).toEqual({ baseSeq: 4, baseBody: 'A', baseStale: undefined, patchOnly: undefined });
		expect(restore(h.draft(), 5, 'X A')).toEqual({ kind: 'patch', text: 'X A U' });
	});
	it('crash before ack when the send landed offers conflict, or clears an equal draft', () => {
		const h = harness();
		h.send();
		h.state.markdown = 'A U V';
		h.tick();
		expect(pair(h.draft())).toEqual({ baseSeq: 4, baseBody: 'A', baseStale: true, patchOnly: undefined });
		expect(restore(h.draft(), 5, 'A U')).toEqual({ kind: 'conflict' });
		expect(offerKeptDraft('u', 'i', 'A U V', () => false)).toBeNull();
		expect(h.draft()).toBeNull();
	});
	it('crash before ack when the send was refused restores whole over unchanged B0', () => {
		const h = harness();
		h.send();
		h.state.markdown = 'A U V';
		h.tick();
		expect(pair(h.draft())).toEqual({ baseSeq: 4, baseBody: 'A', baseStale: true, patchOnly: undefined });
		expect(restore(h.draft(), 4, 'A')).toEqual({ kind: 'whole', text: 'A U V' });
	});
});
