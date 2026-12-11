// The product text is American English. This guard keeps British spellings
// out of the web UI: Svelte markup text and string/template literals in the
// non-test .svelte, .ts and .js files under web/src (*.test.*, *.spec.* and the
// web/src/test harness directory are skipped).
//
// The word list is scripts/american-english-words.txt, shared with
// internal/buildtools/american_english_test.go (which covers Go string
// literals, docs, skills and templates). Matching is whole word and
// case-insensitive. A string that is a single lowercase token (for example
// 'cancelled' or 'checkout') is a stored value, key or code, not prose, and is
// skipped. Other exceptions go in scripts/american-english-allow.txt as
// "<path>:<word or context>  # reason"; this test reads the entries under
// web/ and fails on any that no longer match.
//
// The tokenizer is deliberately small. Its limits:
//   - Script: handles // and /* */ comments, '...' and "..." strings, template
//     literals (the literal parts are text, ${...} is scanned as code,
//     recursively) and regex literals after an operator or opening bracket. A
//     regex in any other position (for example after `)`) is read as code, so a
//     quote inside it could start a false string.
//   - Markup: skips <!-- --> comments and <style> blocks, scans <script> blocks
//     and {...} expressions as script, and treats text between tags and quoted
//     attribute values as prose. Tag and attribute names are not scanned. A `>`
//     inside an unquoted attribute expression is assumed to be inside {...}.
//   - It does not understand TypeScript generics, JSX, or `<` comparisons in
//     markup text; those read as text, which can only over-report.
import { describe, expect, it } from 'vitest';
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative, resolve, sep } from 'node:path';

const repoRoot = resolve(__dirname, '..', '..', '..');
const webSrc = join(repoRoot, 'web', 'src');
const wordsFile = 'scripts/american-english-words.txt';
const allowFile = 'scripts/american-english-allow.txt';
const singleLowercaseToken = /^[a-z0-9_.:-]+$/;

interface Piece {
	text: string;
	offset: number;
}

interface Allow {
	path: string;
	token: string;
	line: number;
	used: boolean;
}

function loadWords(): RegExp {
	const words = readFileSync(join(repoRoot, wordsFile), 'utf8')
		.split('\n')
		.map((l) => l.trim())
		.filter((l) => l !== '' && !l.startsWith('#'));
	if (words.length === 0) throw new Error(`${wordsFile} lists no words`);
	words.sort((a, b) => b.length - a.length);
	const escaped = words.map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
	return new RegExp(`\\b(${escaped.join('|')})\\b`, 'gi');
}

function loadAllow(): Allow[] {
	const out: Allow[] = [];
	readFileSync(join(repoRoot, allowFile), 'utf8')
		.split('\n')
		.forEach((raw, i) => {
			const line = raw.trim();
			if (line === '' || line.startsWith('#')) return;
			const hash = line.indexOf('#');
			if (hash < 0 || line.slice(hash + 1).trim() === '') {
				throw new Error(`${allowFile}:${i + 1}: entry has no reason: ${line}`);
			}
			const entry = line.slice(0, hash).trim();
			const colon = entry.indexOf(':');
			if (colon <= 0 || entry.slice(colon + 1).trim() === '') {
				throw new Error(`${allowFile}:${i + 1}: want <path>:<word or context>  # reason`);
			}
			const path = entry.slice(0, colon);
			if (!path.startsWith('web/')) return;
			out.push({ path, token: entry.slice(colon + 1).trim(), line: i + 1, used: false });
		});
	return out;
}

function listSources(dir: string, out: string[] = []): string[] {
	for (const ent of readdirSync(dir, { withFileTypes: true })) {
		const p = join(dir, ent.name);
		if (ent.isDirectory()) {
			if (ent.name === 'node_modules' || ent.name.startsWith('.')) continue;
			// web/src/test holds test harness code, not product text.
			if (p === join(webSrc, 'test')) continue;
			listSources(p, out);
		} else if (/\.(svelte|ts|js)$/.test(ent.name) && !/\.(test|spec)\.(ts|js)$/.test(ent.name)) {
			out.push(p);
		}
	}
	return out;
}

const regexPrecursor = /[(,=:[!&|?{};+\-*%<>~^]/;

/** Scan script from `start`; stop at the `}` that closes depth 0 when
 *  `untilBrace`, returning the index after it. */
function scanScript(src: string, start: number, pieces: Piece[], untilBrace: boolean): number {
	let i = start;
	let depth = 0;
	let prev = '';
	while (i < src.length) {
		const c = src[i];
		const n = src[i + 1];
		if (c === '/' && n === '/') {
			const e = src.indexOf('\n', i);
			i = e < 0 ? src.length : e;
			continue;
		}
		if (c === '/' && n === '*') {
			const e = src.indexOf('*/', i + 2);
			i = e < 0 ? src.length : e + 2;
			continue;
		}
		if (c === '/' && (prev === '' || regexPrecursor.test(prev))) {
			let j = i + 1;
			let inClass = false;
			while (j < src.length && src[j] !== '\n') {
				if (src[j] === '\\') j++;
				else if (src[j] === '[') inClass = true;
				else if (src[j] === ']') inClass = false;
				else if (src[j] === '/' && !inClass) break;
				j++;
			}
			i = j + 1;
			prev = '/';
			continue;
		}
		if (c === "'" || c === '"') {
			let j = i + 1;
			while (j < src.length && src[j] !== c && src[j] !== '\n') {
				if (src[j] === '\\') j++;
				j++;
			}
			pieces.push({ text: src.slice(i + 1, j), offset: i + 1 });
			i = j + 1;
			prev = 'a';
			continue;
		}
		if (c === '`') {
			let j = i + 1;
			let partStart = j;
			while (j < src.length && src[j] !== '`') {
				if (src[j] === '\\') {
					j += 2;
					continue;
				}
				if (src[j] === '$' && src[j + 1] === '{') {
					pieces.push({ text: src.slice(partStart, j), offset: partStart });
					j = scanScript(src, j + 2, pieces, true);
					partStart = j;
					continue;
				}
				j++;
			}
			pieces.push({ text: src.slice(partStart, j), offset: partStart });
			i = j + 1;
			prev = 'a';
			continue;
		}
		if (c === '{') depth++;
		if (c === '}') {
			if (untilBrace && depth === 0) return i + 1;
			depth--;
		}
		if (!/\s/.test(c)) prev = c;
		i++;
	}
	return i;
}

function scanSvelte(src: string, pieces: Piece[]): void {
	let i = 0;
	let textStart = 0;
	const flushText = (end: number) => {
		if (end > textStart) pieces.push({ text: src.slice(textStart, end), offset: textStart });
	};
	while (i < src.length) {
		if (src.startsWith('<!--', i)) {
			flushText(i);
			const e = src.indexOf('-->', i + 4);
			i = e < 0 ? src.length : e + 3;
			textStart = i;
			continue;
		}
		const block = /^<(script|style)\b[^>]*>/i.exec(src.slice(i, i + 200));
		if (block) {
			flushText(i);
			const bodyStart = i + block[0].length;
			const close = src.indexOf(`</${block[1]}`, bodyStart);
			const bodyEnd = close < 0 ? src.length : close;
			if (block[1].toLowerCase() === 'script') {
				scanScript(src.slice(0, bodyEnd), bodyStart, pieces, false);
			}
			const gt = src.indexOf('>', bodyEnd);
			i = gt < 0 ? src.length : gt + 1;
			textStart = i;
			continue;
		}
		if (src[i] === '{') {
			flushText(i);
			if (src[i + 1] === '/') {
				// A block close such as {/if}: no code, and the slash is not a regex.
				const e = src.indexOf('}', i);
				i = e < 0 ? src.length : e + 1;
				textStart = i;
				continue;
			}
			i = scanScript(src, i + 1, pieces, true);
			textStart = i;
			continue;
		}
		if (src[i] === '<' && /[a-zA-Z/!]/.test(src[i + 1] ?? '')) {
			flushText(i);
			let j = i + 1;
			while (j < src.length && src[j] !== '>') {
				const c = src[j];
				if (c === '{') {
					j = scanScript(src, j + 1, pieces, true);
					continue;
				}
				if (c === '"' || c === "'") {
					let k = j + 1;
					let partStart = k;
					while (k < src.length && src[k] !== c) {
						if (src[k] === '{') {
							pieces.push({ text: src.slice(partStart, k), offset: partStart });
							k = scanScript(src, k + 1, pieces, true);
							partStart = k;
							continue;
						}
						k++;
					}
					pieces.push({ text: src.slice(partStart, k), offset: partStart });
					j = k + 1;
					continue;
				}
				j++;
			}
			i = j + 1;
			textStart = i;
			continue;
		}
		i++;
	}
	flushText(src.length);
}

function lineOf(src: string, offset: number): number {
	let line = 1;
	for (let k = 0; k < offset && k < src.length; k++) if (src[k] === '\n') line++;
	return line;
}

describe('American English guard (web/src)', () => {
	it('has no British spellings in user-visible strings', () => {
		const re = loadWords();
		const allow = loadAllow();
		const bad: string[] = [];
		for (const abs of listSources(webSrc)) {
			const rel = relative(repoRoot, abs).split(sep).join('/');
			const src = readFileSync(abs, 'utf8');
			const pieces: Piece[] = [];
			if (abs.endsWith('.svelte')) scanSvelte(src, pieces);
			else scanScript(src, 0, pieces, false);
			for (const p of pieces) {
				if (singleLowercaseToken.test(p.text.trim())) continue;
				for (const m of p.text.matchAll(re)) {
					const hits = allow.filter(
						(a) =>
							a.path === rel &&
							(a.token.toLowerCase() === m[0].toLowerCase() || p.text.includes(a.token))
					);
					if (hits.length > 0) {
						hits.forEach((a) => (a.used = true));
						continue;
					}
					const ctx = p.text.trim().replace(/\s+/g, ' ');
					bad.push(
						`${rel}:${lineOf(src, p.offset + (m.index ?? 0))}: "${m[0]}" in "${ctx.length > 120 ? ctx.slice(0, 120) + '...' : ctx}"`
					);
				}
			}
		}
		for (const a of allow) {
			if (!a.used) bad.push(`${allowFile}:${a.line}: stale allowlist entry ${a.path}:${a.token} matches nothing`);
		}
		expect(bad, `${bad.length} British spelling finding(s):\n${bad.join('\n')}`).toEqual([]);
	});
});
