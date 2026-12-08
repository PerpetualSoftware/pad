import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

// TASK-5031 wiring. selfMentionHighlight.test.ts drives the extension through a
// real editor and says nothing about whether Editor.svelte mounts it.
// Source-level, like codeBlockCopyWiring.test.ts: mounting Editor.svelte pulls
// in the collab provider.

const editorSrc = readFileSync(fileURLToPath(new URL('./Editor.svelte', import.meta.url)), 'utf8');
const materializerSrc = readFileSync(fileURLToPath(new URL('../../collab/materializer/entry.ts', import.meta.url)), 'utf8');

describe('TASK-5031 self-mention highlight wiring in Editor.svelte', () => {
	it('registers the extension with the signed-in username', () => {
		expect(editorSrc).toContain("from './extensions/selfMentionHighlight'");
		expect(editorSrc).toMatch(/SelfMentionHighlight\.configure\(\{\s*getUsername:\s*\(\)\s*=>\s*authStore\.user\?\.username \?\? ''\s*\}\)/);
	});

	it('rebuilds the decorations when the viewer changes', () => {
		expect(editorSrc).toMatch(/setMeta\(selfMentionKey, true\)/);
	});

	it('the materializer does not load it (decoration-only, no persisted shape)', () => {
		expect(materializerSrc).not.toContain('selfMentionHighlight');
	});
});
