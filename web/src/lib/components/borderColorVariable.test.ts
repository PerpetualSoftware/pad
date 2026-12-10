import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { expect, it } from 'vitest';

const srcDir = fileURLToPath(new URL('../../', import.meta.url));
const self = fileURLToPath(import.meta.url);
const appCss = readFileSync(new URL('../../app.css', import.meta.url), 'utf8');

function walk(dir: string): string[] {
	const files: string[] = [];
	for (const entry of readdirSync(dir, { withFileTypes: true })) {
		if (entry.name === 'node_modules') continue;
		const path = join(dir, entry.name);
		if (entry.isDirectory()) files.push(...walk(path));
		else if (/\.(svelte|css|ts)$/.test(entry.name) && path !== self) files.push(path);
	}
	return files;
}

// Built from parts so this file does not itself match a repo-wide grep for it.
const undefinedVar = '--border' + '-color';
const needle = `var(${undefinedVar}`;

it(`BUG-5107: no component uses the undefined ${undefinedVar} variable`, () => {
	// app.css never defines that variable, so using it with a #ddd fallback always
	// falls back (a light line in the dark theme), and using it with no fallback is
	// invalid at computed-value time and draws no border at all. Use var(--border).
	const offenders: string[] = [];
	for (const file of walk(srcDir)) {
		readFileSync(file, 'utf8')
			.split('\n')
			.forEach((line, i) => {
				if (line.includes(needle)) offenders.push(`${file.slice(srcDir.length)}:${i + 1}`);
			});
	}
	expect(offenders).toEqual([]);

	for (const theme of [':root', '[data-theme="light"]', ':root:not([data-theme="dark"])']) {
		const start = appCss.indexOf(`${theme} {`);
		expect(start, theme).toBeGreaterThanOrEqual(0);
		const declarations = appCss.slice(start).split('}')[0];
		expect(declarations, theme).toMatch(/--border:\s*[^;]+;/);
	}
});
