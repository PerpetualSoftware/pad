import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';

// BUG-3850 wiring (CONVE-19 shape: the tracker and provider are tested where
// they are built; this pins that ItemDetail binds them). Source-level, like
// signOutGuardWiring: it fails when a binding is removed or pointed elsewhere,
// not when the bound code misbehaves.
describe('BUG-3850: confirmed base wiring in ItemDetail', () => {
	const src = readFileSync('src/lib/components/items/ItemDetail.svelte', 'utf8');
	const provider = src.slice(src.indexOf('new CollabProvider(itemId, doc, {'));
	const tracker = src.slice(src.indexOf('const confirmedBase = createConfirmedBaseTracker({'));
	const trackerBody = tracker.slice(0, tracker.indexOf('\n\t});'));
	const snapshot = src.slice(src.indexOf('function crashDraftSnapshot()'));
	const snapshotBody = snapshot.slice(0, snapshot.indexOf('\n\t}\n'));

	it('finds the sites (vantage point)', () => {
		expect(provider.length).toBeLessThan(src.length);
		expect(trackerBody.length).toBeGreaterThan(0);
		expect(snapshotBody.length).toBeGreaterThan(0);
	});

	it('the provider refreshes the base on the confirming barrier ack', () => {
		const options = provider.slice(0, provider.indexOf('\n\t\t});'));
		expect(options).toContain('onConfirmed: () => confirmedBase.refresh(),');
	});

	it('the provider\'s pre-send hook reaches the crash keeper (BUG-3850)', () => {
		const options = provider.slice(0, provider.indexOf('\n\t\t});'));
		expect(options).toMatch(/onLocalSend: \(\) => \{\s*for \(const fn of localSendListeners\) fn\(\);\s*\},/);
		expect(src).toMatch(/registerCrashDraftKeeper\(\{[\s\S]*?onSent: \(fn\) => \{\s*localSendListeners\.add\(fn\);\s*return \(\) => localSendListeners\.delete\(fn\);\s*\},[\s\S]*?\}\);/);
	});

	it('the crash keeper refreshes it on every tick', () => {
		expect(src).toMatch(/registerCrashDraftKeeper\(\{[\s\S]*?observe: confirmedBase\.refresh,[\s\S]*?\}\);/);
	});

	it('the tracker reads the provider through providerConfirmed, never in raw mode', () => {
		expect(trackerBody).toContain('confirmed: () => providerConfirmed(collabProvider),');
		expect(trackerBody).toMatch(/context: \(\) => \{[\s\S]*!rawMode \? ctx : null;/);
	});

	it('with no confirmed snapshot, the kept draft falls back to the row flagged stale', () => {
		expect(snapshotBody).toContain('if (!confirmed) return { markdown: md, ...base, baseStale: true, patchOnly: true };');
	});

	it('the kept draft carries the confirmed snapshot and its seq', () => {
		expect(snapshotBody).toContain(
			'return { markdown: md, baseSeq: confirmed.seq, baseBody: confirmed.markdown, ...(confirmed.remoteAfter || confirmed.sentAfter ? { baseStale: true } : {}), patchOnly: true };',
		);
	});

	it('BUG-3854: raw-mode crash draft return has no patchOnly', () => {
		const rawReturn = snapshotBody.match(/if \(rawContentSaver\.dirty && rawContentSaver\.pending !== null\)[^\n]+/)?.[0];
		expect(rawReturn).toBeDefined();
		expect(rawReturn).not.toContain('patchOnly');
	});

	it('BUG-3854: draftAppliesAsPatch is imported from draftPatch and not defined locally', () => {
		expect(src).toMatch(/import \{[^}]*\bdraftAppliesAsPatch\b[^}]*\} from '#lib\/items\/draftPatch\.ts';/);
		expect(src).not.toContain('function draftAppliesAsPatch');
	});

	it('BUG-3854 / BUG-4994: mayReplaceElsewhere binding delegates to restoreMayReplaceElsewhere', () => {
		expect(src).toMatch(
			/mayReplaceElsewhere=\{canEdit && restoreMayReplaceElsewhere\(refusedDraft, item\?\.seq \?\? 0\)\}/,
		);
	});

	it('the tracker reads the remote-only counter, and restore goes through restoreEdits', () => {
		expect(trackerBody).toContain('remoteVersion: () => collabProvider?.remoteDocVersion ?? 0,');
		expect(trackerBody).toContain('sentVersion: () => collabProvider?.localSentVersion ?? 0,');
		const apply = src.slice(src.indexOf('async function applyRefusedDraftChanges('));
		// TASK-3855: with the live body when the stale base reconciles against it.
		expect(apply.slice(0, apply.indexOf('\n\t}\n'))).toContain('const edits = restoreEdits(d, live);');
	});

	it('the editor refreshes it before every local change', () => {
		expect(src).toMatch(/const ed = editorInstance;\s*if \(!ed\) return;\s*return registerRefreshBeforeLocalChange\(ed as never, confirmedBase\.refresh\);/);
	});

	it('the patch restore waits on restoreWaitsForEditor over the provider and the mounted editor, and the notice gets the reason', () => {
		expect(src).toContain('restoreWaitsForEditor(collabProvider, !!editorInstance)');
		// TASK-3855: a stale base waits too when it restores against the live body.
		expect(src).toMatch(/let restoreBlocked = \$derived\([\s\S]*?refusedDraft && \(!refusedDraft\.baseStale \|\| restoreReadsLive\(refusedDraft, item\?\.seq \?\? 0\)\) && !rawMode && draftAppliesAsPatch\(refusedDraft, item\?\.seq \?\? 0\) && restoreWaitsForEditor\(collabProvider, !!editorInstance\)[\s\S]*?\? RESTORE_WAITS_FOR_EDITOR[\s\S]*?: null,/);
		expect(src).toMatch(/if \(draftAppliesAsPatch\(d, item\.seq \?\? 0\)\) \{\s*if \(restoreBlocked\) return;\s*await applyRefusedDraftChanges\(d\);/);
		expect(src).toContain('restoreBlocked={restoreBlocked}');
	});

	describe('TASK-3855: a stale base restores against the live body', () => {
		const apply = src.slice(src.indexOf('async function applyRefusedDraftChanges('));
		const applyBody = apply.slice(0, apply.indexOf('\n\t}\n'));
		const restore = src.slice(src.indexOf('async function restoreRefusedDraft('));
		const restoreBody = restore.slice(0, restore.indexOf('\n\t}\n'));
		const firstAwait = applyBody.indexOf('await ');

		it('reads the live body synchronously, before any await, only from a synced editor on this item', () => {
			const read = applyBody.indexOf('collabFlusher.snapshot(ctx)');
			expect(read).toBeGreaterThan(0);
			expect(read).toBeLessThan(firstAwait);
			expect(applyBody).toMatch(/restoreReadsLive\(d, item\.seq \?\? 0\) && !rawMode && !restoreWaitsForEditor\(collabProvider, !!editorInstance\) && ctx && !ctx\.retired && ctx\.itemId === item\.id\s*\? collabFlusher\.snapshot\(ctx\)\s*: null/);
		});

		it('a live body that already holds the draft resolves it with its own toast', () => {
			expect(applyBody).toMatch(/if \(edits\.length === 0 && live !== null\) \{[\s\S]*?resolveKeptDraft\(userId, reqItemId, d\.markdown\);\s*refusedDraft = null;\s*toastStore\.show\('Nothing to restore: the item already has these changes', 'info'\);/);
		});

		it('checks the answer against the read: clean clears the draft, a mismatch keeps it and says so', () => {
			expect(applyBody).toContain("const outcome = live === null ? 'clean' : restoreOutcome(res, live, d.markdown);");
			expect(applyBody).toMatch(/if \(outcome === 'clean'\) \{\s*resolveKeptDraft\(userId, reqItemId, d\.markdown\);\s*refusedDraft = null;\s*restoredDraftResult = \{ itemId: reqItemId, diff: res\.diff \};\s*toastStore\.show\('Applied your kept changes', 'success'\);\s*\} else \{\s*restoredDraftResult = \{ itemId: reqItemId, diff: res\.diff \};\s*toastStore\.show\('Your kept changes were applied, but the item changed at the same moment\. Check the result below; your kept text is still here\.', 'info'\);\s*\}/);
		});

		it('a reused op_key (the same draft, other edits) takes the conflict notice', () => {
			expect(applyBody).toMatch(/e\.code === 'patch_anchor_missing' \|\| e\.code === 'patch_anchor_ambiguous' \|\| e\.code === 'idempotency_key_reused'\)\) \{\s*refusedDraftConflict = /);
		});

		it('a stored copy that turned stale goes ahead when it restores against the live body', () => {
			expect(restoreBody).toMatch(/const ctx = activeCollabContext;\s*if \(stored\.patchOnly && restoreReadsLive\(stored, item\.seq \?\? 0\) && !rawMode && !restoreWaitsForEditor\(collabProvider, !!editorInstance\) && ctx && !ctx\.retired && ctx\.itemId === item\.id\) \{\s*d = stored;\s*\} else \{\s*return;\s*\}/);
		});

		it('the notice shows a stale draft as blocked unless it restores against the live body (raw mode always blocked)', () => {
			expect(src).toContain('baseStale={refusedDraft.baseStale === true && (rawMode || !restoreReadsLive(refusedDraft, item?.seq ?? 0))}');
		});

		it('a draft that restores against the live body says its text may not all have reached the server', () => {
			expect(src).toContain('partlyLanded={!rawMode && restoreReadsLive(refusedDraft, item?.seq ?? 0)}');
		});

		it('imports the helpers from draftPatch', () => {
			expect(src).toMatch(/import \{[^}]*\brestoreReadsLive\b[^}]*\brestoreOutcome\b[^}]*\} from '#lib\/items\/draftPatch\.ts';/);
		});
	});
});
