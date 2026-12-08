import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

/**
 * TASK-5031: ItemTimeline removes .comment-flash after FLASH_MS. If that is
 * shorter than the CSS animation in app.css, the class removal cuts the
 * flash short. Pin FLASH_MS >= the animation duration at the source.
 */
function read(rel: string): string {
	return readFileSync(fileURLToPath(new URL(rel, import.meta.url)), 'utf8');
}

describe('comment flash duration', () => {
	it('FLASH_MS outlasts the comment-flash CSS animation', () => {
		const svelte = read('./ItemTimeline.svelte');
		const css = read('../../../app.css');

		const ms = svelte.match(/const FLASH_MS = (\d+);/);
		expect(ms, 'FLASH_MS constant in ItemTimeline.svelte').not.toBeNull();
		const flashMs = Number(ms![1]);

		const anim = css.match(/animation:\s*comment-flash-fade\s+(\d+(?:\.\d+)?)(ms|s)\b/);
		expect(anim, 'comment-flash-fade animation in app.css').not.toBeNull();
		const cssMs = Number(anim![1]) * (anim![2] === 's' ? 1000 : 1);

		expect(flashMs).toBeGreaterThanOrEqual(cssMs);
	});
});
