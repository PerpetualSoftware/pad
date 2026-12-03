import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { describe, expect, it } from 'vitest';
import { createRawBase, type RawBaseTracker } from './rawBase';

// Execute ItemDetail's actual synchronous adoption and first-edit functions.
// The browser spec covers the real Reload/SSE/render/save path; this isolates
// the clean vs typing decision without mocking the rest of the component.
const source = readFileSync('src/lib/components/items/ItemDetail.svelte', 'utf8').split('</script>')[0].replace(/^<script[^>]*>/, '');
const ast = ts.createSourceFile('ItemDetail.ts', source, ts.ScriptTarget.Latest, true);
const functions = ['adoptServerItem', 'handleRawContentUpdate'].map((name) => {
	const node = ast.statements.find((n) => ts.isFunctionDeclaration(n) && n.name?.text === name);
	if (!node) throw new Error(`Missing ${name}`);
	return node.getText(ast);
}).join('\n');
type Row = { seq: number; content: string; content_state: string };
const old: Row = { seq: 4, content: 'A', content_state: 'stored' };
const fresh: Row = { seq: 5, content: 'OTHER A', content_state: 'new' };
function harness(seed: string | null = null, pending: string | null = null) {
	const rawBase = createRawBase();
	if (seed !== null || pending !== null) rawBase.seed(old.seq, old.content);
	const js = ts.transpileModule(`
		let item = ${JSON.stringify(old)};
		let rawMode = true, collabProvider = null, localDirty = false;
		let rawSeedMarkdown = seed;
		const mutationsEnabled = true, contentDebounceTimer = undefined;
		const editorStore = { setDirty() {} };
		const rawContentSaver = { pending, queue(text) { this.pending = text; } };
		const withInflightTags = (row) => row.seq < item.seq ? item : row;
		${functions}
		return {
			adopt(row) { item = adoptServerItem(row); return item; },
			edit: handleRawContentUpdate,
		};
	`, { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText;
	const run = new Function('rawBase', 'seed', 'pending', js) as (
		rawBase: RawBaseTracker, seed: string | null, pending: string | null,
	) => { adopt(row: Row): Row; edit(text: string): void };
	return { rawBase, ...run(rawBase, seed, pending) };
}

describe('BUG-4996: raw server adoption after Reload', () => {
	it('clean unseeded editor displays the received pair before the next edit seeds its save', () => {
		const h = harness(); // conflict Reload reset the tracker and seed
		const shown = h.adopt(fresh);
		h.edit(`${shown.content} USER`);
		expect.soft(shown).toEqual(fresh);
		expect(h.rawBase.current).toEqual({ seq: 5, content: 'OTHER A' });
	});
	it.each([
		['typing after Reload', null, 'A USER'],
		['rich-to-raw seed', 'A', null],
	] as const)('preserves the shown text and old save base while %s', (_label, seed, pending) => {
		const h = harness(seed, pending);
		expect(h.adopt(fresh)).toEqual({ ...fresh, content: old.content, content_state: old.content_state });
		h.edit('A USER MORE');
		expect(h.rawBase.current).toEqual({ seq: 4, content: 'A' });
	});
});
