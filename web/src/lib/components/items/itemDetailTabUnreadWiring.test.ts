import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';

const SOURCE = readFileSync(new URL('./ItemDetail.svelte', import.meta.url), 'utf8');
const SCRIPT = SOURCE.split('</script>')[0];

function extractTitleEffect(src: string): string {
	const setTitleIdx = src.indexOf('titleStore.setPageTitle(');
	expect(setTitleIdx).toBeGreaterThan(-1);

	const effectStart = src.lastIndexOf('$effect(', setTitleIdx);
	expect(effectStart).toBeGreaterThan(-1);

	// Walk balanced braces for the effect callback body.
	const openBrace = src.indexOf('{', effectStart);
	expect(openBrace).toBeGreaterThan(-1);

	let depth = 0;
	for (let i = openBrace; i < src.length; i++) {
		if (src[i] === '{') depth++;
		else if (src[i] === '}') {
			depth--;
			if (depth === 0) {
				return src.slice(effectStart, i + 1);
			}
		}
	}
	throw new Error('Could not find closing brace for title $effect');
}

describe('ItemDetail tabUnread wiring', () => {
	it('calls tabUnread.setTarget inside untrack after the peeking guard in the title effect', () => {
		const effectBlock = extractTitleEffect(SCRIPT);

		const peekingGuardIdx = effectBlock.indexOf('if (peeking) return;');
		expect(peekingGuardIdx).toBeGreaterThan(-1);

		const setTargetMatch = effectBlock.match(/untrack\(\s*\(\)\s*=>\s*tabUnread\.setTarget\(/);
		expect(setTargetMatch).not.toBeNull();
		expect(setTargetMatch!.index!).toBeGreaterThan(peekingGuardIdx);
	});

	it('releases the captured target from a cleanup returned by the title effect', () => {
		const effectBlock = extractTitleEffect(SCRIPT);

		expect(effectBlock).toMatch(/return\s*\(\)\s*=>\s*\{[\s\S]*tabUnread\.release\(/);
	});
});
