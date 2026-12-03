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
		expect(src).toMatch(/import \{[^}]*\bdraftAppliesAsPatch\b[^}]*\} from '\$lib\/items\/draftPatch';/);
		expect(src).not.toContain('function draftAppliesAsPatch');
	});

	it('BUG-3854: mayReplaceElsewhere binding requires patchOnly, baseStale and !draftAppliesAsPatch', () => {
		expect(src).toMatch(
			/mayReplaceElsewhere=\{refusedDraft\.patchOnly === true && refusedDraft\.baseStale === true && !draftAppliesAsPatch\(refusedDraft, item\?\.seq \?\? 0\)\}/,
		);
	});

	it('the tracker reads the remote-only counter, and restore goes through restoreEdits', () => {
		expect(trackerBody).toContain('remoteVersion: () => collabProvider?.remoteDocVersion ?? 0,');
		expect(trackerBody).toContain('sentVersion: () => collabProvider?.localSentVersion ?? 0,');
		const apply = src.slice(src.indexOf('async function applyRefusedDraftChanges('));
		expect(apply.slice(0, apply.indexOf('\n\t}\n'))).toContain('const edits = restoreEdits(d);');
	});

	it('the editor refreshes it before every local change', () => {
		expect(src).toMatch(/const ed = editorInstance;\s*if \(!ed\) return;\s*return registerRefreshBeforeLocalChange\(ed as never, confirmedBase\.refresh\);/);
	});

	it('the patch restore waits on restoreWaitsForEditor over the provider and the mounted editor, and the notice gets the reason', () => {
		expect(src).toContain('restoreWaitsForEditor(collabProvider, !!editorInstance)');
		expect(src).toMatch(/let restoreBlocked = \$derived\([\s\S]*?refusedDraft && !refusedDraft\.baseStale && !rawMode && draftAppliesAsPatch\(refusedDraft, item\?\.seq \?\? 0\) && restoreWaitsForEditor\(collabProvider, !!editorInstance\)[\s\S]*?\? RESTORE_WAITS_FOR_EDITOR[\s\S]*?: null,/);
		expect(src).toMatch(/if \(draftAppliesAsPatch\(d, item\.seq \?\? 0\)\) \{\s*if \(restoreBlocked\) return;\s*await applyRefusedDraftChanges\(d\);/);
		expect(src).toContain('restoreBlocked={restoreBlocked}');
	});
});
