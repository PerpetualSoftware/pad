import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { parse, type AST } from 'svelte/compiler';
import { describe, expect, it } from 'vitest';

const src = fileURLToPath(new URL('..', import.meta.url));

interface Finding {
	selector: string;
	property: string;
	value: string;
}

interface AllowlistEntry {
	id: string;
	file: string;
	selector: string;
	value: string;
	reason: string;
}

const RAW_PX = /(?<![a-zA-Z0-9_-])(?:\d+\.?\d*|\.\d+)px\b/i;
const USES_TEXT_SCALE = /var\(\s*--text-scale\b/;

// Blank script bodies while preserving line numbers (same optimization as
// touchFieldFontFloor.test.ts).
function withoutScripts(source: string): string {
	return source.replace(
		/(<script\b[^>]*>)([\s\S]*?)(<\/script>)/g,
		(_, open: string, body: string, close: string) => open + body.replace(/[^\n]/g, ' ') + close,
	);
}

function normalizeSpace(text: string): string {
	return text.replace(/\s+/g, ' ').trim();
}

function scanCss(source: string, isPlainCss = false): {
	converted: number;
	raw: Finding[];
	mediaRules: Array<{ prelude: string; blockText: string }>;
} {
	const wrapped = isPlainCss ? `<style>\n${source}\n</style>` : withoutScripts(source);
	const { css } = parse(wrapped, { modern: true });
	let converted = 0;
	const raw: Finding[] = [];
	const mediaRules: Array<{ prelude: string; blockText: string }> = [];

	function walk(nodes: AST.CSS.Block['children'], selectorContext: string) {
		for (const node of nodes) {
			if (node.type === 'Declaration') {
				const prop = node.property.toLowerCase();
				if (prop !== 'font-size' && prop !== 'font') continue;
				const value = normalizeSpace(node.value);
				if (!RAW_PX.test(value)) continue;
				if (USES_TEXT_SCALE.test(value)) {
					converted++;
				} else {
					raw.push({ selector: selectorContext, property: prop, value });
				}
				continue;
			}
			if (!node.block) continue;
			if (node.type === 'Atrule' && node.name.toLowerCase() === 'media') {
				const prelude = normalizeSpace(node.prelude);
				mediaRules.push({ prelude, blockText: wrapped.slice(node.block.start, node.block.end) });
				if (/^print\b/i.test(prelude)) continue;
				walk(node.block.children, selectorContext);
				continue;
			}
			if (node.type === 'Rule') {
				const sel = normalizeSpace(wrapped.slice(node.prelude.start, node.prelude.end));
				walk(node.block.children, selectorContext ? `${selectorContext} ${sel}` : sel);
				continue;
			}
			walk(node.block.children, selectorContext);
		}
	}

	walk(css?.children ?? [], '');
	return { converted, raw, mediaRules };
}

const ALLOWLIST: readonly AllowlistEntry[] = [
	{
		id: 'app.css touch-field floor',
		file: 'app.css',
		selector: '.ProseMirror',
		value: 'max(16px, var(--touch-field-font-size, 1em))',
		reason: 'Prevents iOS Safari focus zoom on coarse-pointer text inputs.',
	},
	{
		id: 'Composer.svelte mobile textarea floor',
		file: 'lib/components/chat/Composer.svelte',
		selector: '.box textarea',
		value: '16px',
		reason: 'Prevents iOS Safari focus zoom on the chat composer textarea.',
	},
	{
		id: 'FieldEditor.svelte hidden date input floor',
		file: 'lib/components/fields/FieldEditor.svelte',
		selector: '.date-hidden-input',
		value: '16px',
		reason: 'Prevents iOS Safari focus zoom when focusing the hidden native date input.',
	},
	{
		id: 'FieldEditor.svelte coarse select trigger floor',
		file: 'lib/components/fields/FieldEditor.svelte',
		selector: '.select-trigger',
		value: '16px',
		reason: 'Matches the 16px touch floor so select triggers align with native inputs.',
	},
	{
		id: 'CommandPalette.svelte mobile search input floor',
		file: 'lib/components/search/CommandPalette.svelte',
		selector: '.search-input',
		value: '16px',
		reason: 'Prevents iOS Safari focus zoom on the mobile command palette input.',
	},
	{
		id: 'BottomNav.svelte needs-count badge floor',
		file: 'lib/components/layout/BottomNav.svelte',
		selector: '.needs-count',
		value: 'max(11px, 0.65rem)',
		reason: 'Floors the bottom bar needs-count badge at 11px while scaling with root rem above that.',
	},
	{
		id: 'ItemGraph.svelte node ref',
		file: 'lib/components/graph/ItemGraph.svelte',
		selector: '.node-ref',
		value: '11px',
		reason: 'SVG text inside a node box of fixed size; the graph has its own zoom.',
	},
	{
		id: 'ItemGraph.svelte node title',
		file: 'lib/components/graph/ItemGraph.svelte',
		selector: '.node-title',
		value: '10px',
		reason: 'SVG text with a fixed wrap length and line step; the graph has its own zoom.',
	},
];

describe('textScale scanner', () => {
	it.each([
		['one-line rule', '<style>p { font-size: 12px; }</style>'],
		['second declaration on one line', '<style>p { color: red; font-size: 13px; }</style>'],
		['font shorthand', '<style>p { font: 600 13px/1.4 sans-serif; }</style>'],
		['max() without --text-scale', '<style>p { font-size: max(12px, 0.8em); }</style>'],
		['min() without --text-scale', '<style>p { font-size: min(14px, 4vw); }</style>'],
		['clamp() without --text-scale', '<style>p { font-size: clamp(11px, 2vw, 15px); }</style>'],
	])('catches a raw px font size in %s', (_label, source) => {
		const result = scanCss(source);
		expect(result.raw).toHaveLength(1);
		expect(result.converted).toBe(0);
	});

	it('allows scaled px sizes, relative units, and @media print', () => {
		const result = scanCss(`
			<style>
				.a { font-size: calc(13px * var(--text-scale, 1)); }
				.b { font-size: clamp(11px, calc(10px * var(--text-scale, 1)), 12.5px); }
				.c { font-size: 0.9rem; }
				.d { font: inherit; }
				@media print { .e { font-size: 12px; font: 11px sans-serif; } }
			</style>
		`);
		expect(result.raw).toEqual([]);
		expect(result.converted).toBe(2);
	});
});

describe('textScale source guards', () => {
	it('keeps the phone media query in app.css identical to PHONE_MEDIA_QUERY', () => {
		const bpSource = readFileSync(join(src, 'lib/stores/breakpoint.svelte.ts'), 'utf8');
		const match = bpSource.match(/export const PHONE_MEDIA_QUERY\s*=\s*'([^']+)'/);
		expect(match, 'PHONE_MEDIA_QUERY export in breakpoint.svelte.ts').not.toBeNull();
		const phoneQuery = match![1];

		const appCss = readFileSync(join(src, 'app.css'), 'utf8');
		const { mediaRules } = scanCss(appCss, true);
		const phoneRule = mediaRules.find((r) => r.prelude === phoneQuery);
		expect(phoneRule, `app.css @media block matching ${phoneQuery}`).toBeDefined();
		expect(phoneRule!.blockText).toContain('--text-scale');
	});

	it('has no unallowlisted raw px font sizes and no stale allowlist entries', () => {
		const matchedCounts = new Map<string, number>(ALLOWLIST.map((e) => [e.id, 0]));
		const unallowlisted: string[] = [];
		let filesScanned = 0;
		let filesWithConverted = 0;
		let convertedCount = 0;

		for (const rel of readdirSync(src, { recursive: true, encoding: 'utf8' })) {
			const isCss = rel.endsWith('.css');
			const isSvelte = rel.endsWith('.svelte');
			if (!isCss && !isSvelte) continue;

			const file = rel.replaceAll('\\', '/');
			const source = readFileSync(join(src, rel), 'utf8');
			filesScanned++;
			if (isSvelte && !source.includes('<style')) continue;

			const result = scanCss(source, isCss);
			if (result.converted > 0) filesWithConverted++;
			convertedCount += result.converted;

			for (const finding of result.raw) {
				const entry = ALLOWLIST.find(
					(e) => e.file === file && finding.selector.includes(e.selector) && finding.value === e.value,
				);
				if (entry) {
					matchedCounts.set(entry.id, (matchedCounts.get(entry.id) ?? 0) + 1);
				} else {
					unallowlisted.push(`${file} [${finding.selector}] ${finding.property}: ${finding.value}`);
				}
			}
		}

		expect(filesScanned).toBeGreaterThan(100);
		expect(filesWithConverted).toBeGreaterThan(50);
		expect(convertedCount).toBeGreaterThan(150);
		expect(unallowlisted).toEqual([]);

		const stale = ALLOWLIST.filter((e) => (matchedCounts.get(e.id) ?? 0) === 0).map((e) => e.id);
		expect(stale, 'allowlist entries that no longer match anything').toEqual([]);
	});
});
