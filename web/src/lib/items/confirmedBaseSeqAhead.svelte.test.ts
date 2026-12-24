// BUG-3854: item.seq can count a change P that this tab's Y.Doc never
// received (e.g. another tab flushed P over REST while its socket was down and
// SSE bumped item.seq here). When this tab later refreshes its confirmed base
// after a remote change R, baseSeq is already 2 (counting P) while baseBody
// holds only 'A R'. Marking rich crash drafts patchOnly forces anchored patch
// restore at seq == baseSeq so P survives.
import { it, expect, describe, afterEach } from 'vitest';
import * as Y from 'yjs';
import { Editor } from '@tiptap/core';
import Collaboration from '@tiptap/extension-collaboration';
import { headlessExtensions } from '#lib/collab/materializer/headless.ts';
import { createConfirmedBaseTracker, registerRefreshBeforeLocalChange } from './confirmedBase';
import { applyDraftEdits, restoreEdits, draftAppliesAsPatch } from './draftPatch';
import type { RefusedRawDraft } from './refusedRawDraft';

const editors: Editor[] = [];
afterEach(() => {
	for (const ed of editors.splice(0)) ed.destroy();
});
function collabEditor(doc: Y.Doc) {
	const ed = new Editor({ element: document.createElement('div'), extensions: [...headlessExtensions(), Collaboration.configure({ document: doc, field: 'default' })] });
	editors.push(ed);
	return ed;
}
const REMOTE = Symbol('remote');
function push(from: Y.Doc, to: Y.Doc) {
	Y.applyUpdate(to, Y.encodeStateAsUpdate(from, Y.encodeStateVector(to)), REMOTE);
}
function typeAtEnd(ed: Editor, text: string) {
	ed.view.dispatch(ed.state.tr.insertText(text, ed.state.doc.content.size - 1));
}

function setUp() {
	const mine = new Y.Doc();
	const theirs = new Y.Doc();
	const me = collabEditor(mine);
	const them = collabEditor(theirs);
	me.commands.setContent('A');
	push(mine, theirs);
	let version = 0;
	let remote = 0;
	mine.on('update', (_u: Uint8Array, origin: unknown) => {
		version++;
		if (origin === REMOTE) remote++;
	});
	const ctx = {};
	const state = { confirmed: true, seq: 1 };
	const tracker = createConfirmedBaseTracker({
		context: () => ctx,
		confirmed: () => state.confirmed,
		version: () => version,
		remoteVersion: () => remote,
		sentVersion: () => 0,
		snapshot: () => me.state.doc.textContent,
		seq: () => state.seq,
	});
	tracker.refresh();
	const stop = registerRefreshBeforeLocalChange(me as never, tracker.refresh);
	return { mine, theirs, me, them, tracker, state, stop };
}

describe('BUG-3854: confirmed base seq ahead of Y.Doc (unreceived REST write P)', () => {
	it('patchOnly forces anchored restore when seq == baseSeq so P survives', () => {
		const h = setUp();
		expect(h.tracker.current()).toEqual({ markdown: 'A', seq: 1, remoteAfter: false, sentAfter: false });

		// Remote change R arrives in Y.Doc; meanwhile another tab flushed P over
		// REST and SSE bumped seq to 2, without P ever reaching this Y.Doc.
		typeAtEnd(h.them, ' R');
		push(h.theirs, h.mine);
		h.state.seq = 2;
		h.tracker.refresh();

		const base = h.tracker.current()!;
		expect(base).toEqual({ markdown: 'A R', seq: 2, remoteAfter: false, sentAfter: false });

		// User types ' U' and tab dies before flushing.
		typeAtEnd(h.me, ' U');
		h.state.confirmed = false;
		const draft: RefusedRawDraft = {
			markdown: h.me.state.doc.textContent,
			savedAt: 1,
			baseSeq: base.seq,
			baseBody: base.markdown,
			patchOnly: true,
		};
		expect(draft).toEqual({ markdown: 'A R U', savedAt: 1, baseSeq: 2, baseBody: 'A R', patchOnly: true });

		// Premise: item.seq (2) is not greater than baseSeq (2), so a seq-only check
		// would fall back to whole-body restore and drop P.
		expect(2 > draft.baseSeq!).toBe(false);
		expect(draftAppliesAsPatch(draft, 2)).toBe(true);
		const edits = restoreEdits({ markdown: draft.markdown, baseBody: draft.baseBody!, baseStale: draft.baseStale });
		expect(edits).not.toBeNull();
		expect(applyDraftEdits('P A R', edits!)).toBe('P A R U');
		h.stop();
	});
});
