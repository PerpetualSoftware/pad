// app.css rules that must agree with each other, read from the source.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

const css = readFileSync(resolve(__dirname, 'app.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');

/** The text between the braces that follow `opener`. */
function block(opener: string, source = css): string {
	const at = source.indexOf(opener);
	expect(at, `${opener} is in app.css`).toBeGreaterThan(-1);
	const start = source.indexOf('{', at + opener.length - 1) + 1;
	let depth = 1;
	let end = start;
	while (depth > 0) {
		if (source[end] === '{') depth++;
		if (source[end] === '}') depth--;
		end++;
	}
	return source.slice(start, end - 1);
}

const declarations = (body: string) =>
	body.split(';').map((d) => d.trim().replace(/\s+/g, ' ')).filter(Boolean).sort();

describe('light theme', () => {
	it('is the same from the attribute and from the system scheme', () => {
		const chosen = declarations(block('[data-theme="light"] {'));
		const system = declarations(block(':root:not([data-theme="dark"]) {'));
		expect(chosen.length).toBeGreaterThan(30);
		expect(system).toEqual(chosen);
	});

	it('gives way to the print palette in both forms', () => {
		// :root alone is outranked by the system-scheme selector.
		const print = css.slice(css.indexOf('@media print', css.indexOf('[data-theme="light"] {')));
		const selectors = print.slice(print.indexOf('{') + 1, print.indexOf('{', print.indexOf('{') + 1));
		expect(selectors).toContain(':root[data-theme="light"]');
		expect(selectors).toContain(':root:not([data-theme="dark"])');
	});
});

describe('date and time inputs on iOS', () => {
	// The native look there ignores `width: 100%` and runs past the container.
	it('drop the native look, and nothing else does', () => {
		const ios = block('@supports (-webkit-touch-callout: none) {');
		const rule = ios.slice(0, ios.indexOf('}'));
		for (const type of ['date', 'time', 'datetime-local', 'month', 'week']) expect(rule).toContain(`[type="${type}"]`);
		expect(rule).toContain('appearance: none');
		expect(css.replace(ios, '')).not.toMatch(/\[type="date"\][^{}]*\{[^}]*appearance/);
	});

	// Without the native look an empty input is only its padding, about 10px high.
	it('keep a line of height while empty', () => {
		const ios = block('@supports (-webkit-touch-callout: none) {');
		expect(declarations(block('::-webkit-date-and-time-value {', ios))).toContain('min-height: 1lh');
	});
});
