// The Android app sets --safe-top itself, because its web view can report no inset. A page
// that reads env() directly would sit under the clock there.
import { expect, it } from 'vitest';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

const src = join(__dirname, '..');
const files = readdirSync(src, { recursive: true, encoding: 'utf8' }).filter((f) => /\.(svelte|css)$/.test(f));

it('only --safe-top itself reads the top safe area', () => {
	expect(files.length).toBeGreaterThan(100);
	const reading = files.flatMap((f) =>
		readFileSync(join(src, f), 'utf8')
			.split('\n')
			.filter((line) => line.includes('safe-area-inset-top'))
			.map((line) => `${f}: ${line.trim()}`)
	);
	expect(reading).toEqual(['app.css: --safe-top: env(safe-area-inset-top, 0px);']);
});
