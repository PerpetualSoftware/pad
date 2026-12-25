// `--accent` is not a theme variable: app.css defines `--accent-primary`,
// `--accent-primary-strong` and the named colors. A bare use of it drops the
// declaration, and one with a fallback ignores the theme.
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { expect, it } from 'vitest';

const src = fileURLToPath(new URL('..', import.meta.url));
const self = fileURLToPath(import.meta.url);
const undefinedAccent = /var\(\s*--accent\s*[,)]/;

it('recognizes the undefined variable, with and without a fallback', () => {
	expect(undefinedAccent.test('var(--accent)')).toBe(true);
	expect(undefinedAccent.test('var(--accent, #fff)')).toBe(true);
	expect(undefinedAccent.test('var(--accent-primary)')).toBe(false);
});

it('no source file uses the undefined --accent variable', () => {
	const files = readdirSync(src, { recursive: true, encoding: 'utf8' })
		.map((name) => join(src, name))
		.filter((path) => /\.(svelte|css|ts|js|html)$/.test(path) && path !== self);
	expect(files.length).toBeGreaterThan(100);
	const found = files.flatMap((path) =>
		readFileSync(path, 'utf8').split('\n').flatMap((line, i) =>
			undefinedAccent.test(line) ? [`${relative(src, path)}:${i + 1}: ${line.trim()}`] : []));
	expect(found).toEqual([]);
});
