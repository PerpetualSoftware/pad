import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

// TASK-5074 wiring. acceptanceVerdicts.test.ts drives the extension through a
// real editor and says nothing about whether Editor.svelte mounts it or
// ItemDetail feeds it. Source-level, like selfMentionWiring.test.ts: mounting
// Editor.svelte or ItemDetail.svelte pulls in the collab provider.

const read = (rel: string) => readFileSync(fileURLToPath(new URL(rel, import.meta.url)), 'utf8');
const editorSrc = read('./Editor.svelte');
const itemDetailSrc = read('../items/ItemDetail.svelte');
const materializerSrc = read('../../collab/materializer/entry.ts');

describe('TASK-5074 acceptance verdict chips wiring', () => {
	it('Editor registers the extension after the self-mention highlight, reading the prop through a getter', () => {
		expect(editorSrc).toContain("from './extensions/acceptanceVerdicts'");
		const self = editorSrc.indexOf('SelfMentionHighlight.configure(');
		const ac = editorSrc.indexOf('AcceptanceVerdicts.configure(');
		expect(self).toBeGreaterThan(-1);
		expect(ac).toBeGreaterThan(self);
		expect(editorSrc).toMatch(/AcceptanceVerdicts\.configure\(\{\s*getVerdicts:\s*\(\)\s*=>\s*acceptanceVerdicts \?\? \[\]\s*\}\)/);
	});

	it('Editor rebuilds the chips on a prop change by transaction meta, not by remounting', () => {
		expect(editorSrc).toMatch(/setMeta\(acceptanceVerdictKey, true\)/);
	});

	it('ItemDetail mounts the feed and passes its rows to both Editor mounts', () => {
		expect(itemDetailSrc).toContain("import AcceptanceVerdictFeed from '$lib/components/items/AcceptanceVerdictFeed.svelte'");
		expect(itemDetailSrc).toMatch(/<AcceptanceVerdictFeed[^>]*bind:verdicts=\{acVerdicts\}/);
		expect(itemDetailSrc.match(/acceptanceVerdicts=\{acVerdicts\}/g)).toHaveLength(2);
	});

	it('the raw markdown editor gets no chips', () => {
		expect(read('./RawMarkdownEditor.svelte')).not.toContain('acceptanceVerdicts');
	});

	it('the materializer does not load it (decoration-only, no persisted shape)', () => {
		expect(materializerSrc).not.toContain('acceptanceVerdicts');
	});
});
