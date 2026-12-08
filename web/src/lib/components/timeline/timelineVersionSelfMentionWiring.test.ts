import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

// TASK-5067 wiring. DiffView.svelte.test.ts drives highlightSelf through the
// component and says nothing about whether the version card passes it.
// Source-level, like selfMentionWiring.test.ts.

const cardSrc = readFileSync(fileURLToPath(new URL('./TimelineVersionCard.svelte', import.meta.url)), 'utf8');

describe('TASK-5067 self-mention highlight wiring in TimelineVersionCard.svelte', () => {
	it('passes the signed-in username to DiffView', () => {
		expect(cardSrc).toMatch(/<DiffView\b[^>]*\shighlightSelf=\{authStore\.user\?\.username \?\? ''\}/);
	});
});
