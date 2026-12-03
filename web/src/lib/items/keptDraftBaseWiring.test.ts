import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';

// BUG-4994 wiring: every one-shot keep in ItemDetail goes through keepOneShotDraft
// with its known base (or null when no confirmed rich base exists), no bare
// keepRefusedRawDraft call remains in ItemDetail, and RefusedRawDraftNotice binds
// restoreMayReplaceElsewhere so base-less drafts never silently overwrite the body.
describe('BUG-4994: kept draft base and notice wiring in ItemDetail', () => {
	const src = readFileSync('src/lib/components/items/ItemDetail.svelte', 'utf8');

	const keepAtRiskStart = src.indexOf('function keepAtRiskText(userId: string): void {');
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

	it('unload keepalive path reads keepaliveBase before calling keepOneShotDraft(draftUser, ...)', () => {
		const baseIdx = keepalive.indexOf('const keepaliveBase = rawBase.current;');
		const keepIdx = keepalive.indexOf('keepOneShotDraft(draftUser, reqItemId, markdown, keepaliveBase ? { seq: keepaliveBase.seq, body: keepaliveBase.content } : null);');
		expect(baseIdx, 'reads rawBase.current into keepaliveBase').toBeGreaterThan(-1);
		expect(keepIdx, 'calls keepOneShotDraft with keepaliveBase').toBeGreaterThan(-1);
		expect(baseIdx).toBeLessThan(keepIdx);
	});

	it('no bare keepRefusedRawDraft( call remains in ItemDetail.svelte', () => {
		expect(src).not.toContain('keepRefusedRawDraft(');
		expect(src).not.toMatch(/import \{[^}]*\bkeepRefusedRawDraft\b[^}]*\}/);
		expect(src).toMatch(/import \{[^}]*\bkeepOneShotDraft\b[^}]*\} from '\$lib\/items\/refusedRawDraft';/);
	});

	it('RefusedRawDraftNotice binds restoreMayReplaceElsewhere imported from draftPatch', () => {
		expect(src).toMatch(/import \{[^}]*\brestoreMayReplaceElsewhere\b[^}]*\} from '\$lib\/items\/draftPatch';/);
		expect(src).toContain('mayReplaceElsewhere={restoreMayReplaceElsewhere(refusedDraft, item?.seq ?? 0)}');
	});
});
