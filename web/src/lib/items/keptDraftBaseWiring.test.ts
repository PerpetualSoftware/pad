import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';

// BUG-4994 wiring: every one-shot keep in ItemDetail goes through keepOneShotDraft
// with its known base (or null when no confirmed rich base exists), no bare
// keepRefusedRawDraft call remains in ItemDetail, and RefusedRawDraftNotice binds
// restoreMayReplaceElsewhere so base-less drafts never silently overwrite the body.
describe('BUG-4994: kept draft base and notice wiring in ItemDetail', () => {
	const src = readFileSync('src/lib/components/items/ItemDetail.svelte', 'utf8');

	const keepAtRiskStart = src.indexOf('function keepAtRiskText(userId: string, richAtRisk = (p: CollabProvider): boolean => p.editsAtRiskOnClose): void {');
	const keepAtRisk = keepAtRiskStart === -1 ? '' : src.slice(keepAtRiskStart, src.indexOf('\n\t}\n', keepAtRiskStart) + 4);

	const keepaliveStart = src.indexOf('if (keepalive) {');
	const keepalive = keepaliveStart === -1 ? '' : src.slice(keepaliveStart, src.indexOf('\n\t\t\t}\n', keepaliveStart) + 6);

	it('finds the sites (vantage point)', () => {
		expect(keepAtRisk.length).toBeGreaterThan(0);
		expect(keepalive.length).toBeGreaterThan(0);
	});

	it('keepAtRiskText raw branch passes rawBase.current to keepOneShotDraft', () => {
		expect(keepAtRisk).toMatch(/const b = rawBase\.current;\s*keepOneShotDraft\(userId, item\.id, rawContentSaver\.pending, b \? \{ seq: b\.seq, body: b\.content \} : null\);/);
	});

	it('keepAtRiskText rich branch passes confirmedBase.current() with null fallback (no item.seq/item.content fallback)', () => {
		expect(keepAtRisk).toMatch(
			/const c = confirmedBase\.current\(\);\s*if \(md !== null\) keepOneShotDraft\(userId, ctx\.itemId, md, c \? \{ seq: c\.seq, body: c\.markdown \} : null\);/,
		);
		// Pin the lead-ruling choice: rich fallback is strictly null, never item.seq/item.content.
		const richPart = keepAtRisk.slice(keepAtRisk.indexOf('activeCollabContext'));
		expect(richPart).not.toContain('item.seq');
		expect(richPart).not.toContain('item.content');
	});

	it('BUG-4995: keepalive reads its base, notifies the keeper, then writes the one-shot draft', () => {
		const baseIdx = keepalive.indexOf('const keepaliveBase = rawBase.current;');
		const sendIdx = keepalive.indexOf('noteRawSend(markdown);');
		const keepIdx = keepalive.indexOf('keepOneShotDraft(draftUser, reqItemId, markdown, keepaliveBase ? { seq: keepaliveBase.seq, body: keepaliveBase.content } : null);');
		expect(baseIdx, 'reads rawBase.current into keepaliveBase').toBeGreaterThan(-1);
		expect(keepIdx, 'calls keepOneShotDraft with keepaliveBase').toBeGreaterThan(-1);
		expect(sendIdx, 'notifies raw send listeners').toBeGreaterThan(baseIdx);
		expect(sendIdx).toBeLessThan(keepIdx);
	});

	it('BUG-4995: raw snapshot uses rawCrashDraftBase and retains the rich fallback base', () => {
		expect(src).toContain("if (rawContentSaver.dirty && rawContentSaver.pending !== null) return { markdown: rawContentSaver.pending, ...rawCrashDraftBase(rawBase, { seq: item.seq ?? 0, content: item.content ?? '' }) };");
		expect(src).toContain("const base = { baseSeq: item.seq ?? 0, baseBody: item.content ?? '' };");
	});

	it('BUG-4995: every raw send fires localSendListeners through noteRawSend', () => {
		const helper = /function noteRawSend\(text: string\): void \{\s*rawBase\.noteSent\(text\);\s*for \(const fn of localSendListeners\) fn\(\);\s*\}/;
		expect(src).toMatch(helper);
		expect(src.replace(helper, '')).not.toContain('rawBase.noteSent(');
		expect(src.match(/noteRawSend\((?:toSave|markdown)\);/g)).toHaveLength(3);
	});

	it('no bare keepRefusedRawDraft( call remains in ItemDetail.svelte', () => {
		expect(src).not.toContain('keepRefusedRawDraft(');
		expect(src).not.toMatch(/import \{[^}]*\bkeepRefusedRawDraft\b[^}]*\}/);
		expect(src).toMatch(/import \{[^}]*\bkeepOneShotDraft\b[^}]*\} from '#lib\/items\/refusedRawDraft\.ts';/);
	});

	it('RefusedRawDraftNotice binds restoreMayReplaceElsewhere imported from draftPatch', () => {
		expect(src).toMatch(/import \{[^}]*\brestoreMayReplaceElsewhere\b[^}]*\} from '#lib\/items\/draftPatch\.ts';/);
		expect(src).toContain('mayReplaceElsewhere={canEdit && restoreMayReplaceElsewhere(refusedDraft, item?.seq ?? 0)}');
	});
});
