import { readdirSync, readFileSync } from 'node:fs';
import { join, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { parse, type AST } from 'svelte/compiler';
import { expect, it } from 'vitest';

const src = fileURLToPath(new URL('..', import.meta.url));
const excluded = ['checkbox', 'radio', 'range', 'color', 'file', 'button', 'submit', 'reset', 'image', 'hidden'];

it('floors text entry sizes on coarse screens with ID specificity', () => {
	const css = readFileSync(join(src, 'app.css'), 'utf8')
		.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\s/g, '').replaceAll('"', "'");
	const types = excluded.map(type => `[type='${type}']`).join(',');
	expect(css).toContain(
		'@mediascreenand(pointer:coarse){' +
		`:is(input:not(${types}),textarea,select,[contenteditable='true'],.ProseMirror):not(#\\#){` +
		'font-size:max(16px,var(--touch-field-font-size,1em));}'
	);
});

it('leaves pinch zoom available', () => {
	const html = readFileSync(join(src, 'app.html'), 'utf8');
	const viewport = html.match(/<meta\b[^>]*name=["']viewport["'][^>]*>/i);
	expect(viewport).toBeTruthy();
	expect(viewport![0]).not.toMatch(/maximum-scale|user-scalable/i);
});

// The scan reads only the markup and the <style> block, so script bodies are
// blanked before parsing, which was most of the cost. Every character but a
// newline becomes a space, so offsets into the source still hold.
function withoutScripts(source: string) {
	return source.replace(/(<script\b[^>]*>)([\s\S]*?)(<\/script>)/g,
		(_, open: string, body: string, close: string) => open + body.replace(/[^\n]/g, ' ') + close);
}

function scan(source: string) {
	const { fragment, css } = parse(withoutScripts(source), { modern: true });
	const fields: { tag: string; classes: string[]; attributes: Map<string, string> }[] = [];
	const issues: string[] = [];

	function visit(node: unknown) {
		if (!node || typeof node !== 'object') return;
		if ('type' in node && node.type === 'RegularElement') {
			const { name: tag, attributes } = node as AST.RegularElement;
			const attrs = new Map<string, string>();
			const classes: string[] = [];
			for (const attr of attributes) {
				if (attr.type === 'ClassDirective') classes.push(attr.name);
				if (attr.type !== 'Attribute') continue;
				const value = Array.isArray(attr.value)
					? attr.value.map(v => v.type === 'Text' ? v.data : '').join(' ') : '';
				attrs.set(attr.name, value);
				if (attr.name === 'class') classes.push(...value.split(/\s+/));
			}
			if ((tag === 'input' && !excluded.includes(attrs.get('type') ?? '')) ||
				tag === 'textarea' || tag === 'select' || attrs.get('contenteditable') === 'true' ||
				classes.includes('ProseMirror')) {
				fields.push({ tag, classes, attributes: attrs });
				if (attrs.has('style') || attributes.some(a =>
					a.type === 'StyleDirective' && ['font', 'font-size'].includes(a.name))) {
					issues.push(`inline style on ${tag}`);
				}
			}
		}
		for (const [key, value] of Object.entries(node)) if (key !== 'parent') visit(value);
	}
	visit(fragment);

	// Match the subject of each selector. An input earlier in the selector
	// (e.g. input + label) doesn't receive the declaration.
	function targetsField(list: AST.CSS.SelectorList): boolean {
		return list.children.some(selector => {
			const parts = selector.children.at(-1)!.selectors;
			return parts.some(part => {
				if (part.type === 'PseudoClassSelector' && part.args && ['global', 'is', 'where'].includes(part.name))
					return targetsField(part.args);
				if (part.type === 'ClassSelector' && part.name === 'ProseMirror') return true;
				if (part.type === 'AttributeSelector' && part.name === 'contenteditable') return true;
				return false;
			}) || fields.some(field => parts.every(part => {
				switch (part.type) {
					case 'TypeSelector': return part.name === field.tag || part.name === '*';
					case 'ClassSelector': return field.classes.includes(part.name);
					case 'IdSelector': return field.attributes.get('id') === part.name;
					case 'AttributeSelector': return field.attributes.has(part.name) &&
						(part.matcher !== '=' || field.attributes.get(part.name) === part.value?.replace(/['"]/g, ''));
					case 'PseudoElementSelector': return false;
					case 'PseudoClassSelector': return !['global', 'is', 'where'].includes(part.name);
					default: return false;
				}
			}));
		});
	}

	function check(nodes: AST.CSS.Block['children']) {
		for (const node of nodes) {
			if (node.type === 'Declaration' || !node.block) continue;
			if (node.type === 'Atrule' && node.name === 'media' && /^print\b/.test(node.prelude)) continue;
			check(node.block.children);
			if (node.type !== 'Rule' || !targetsField(node.prelude)) continue;
			const declarations = node.block.children.filter(d => d.type === 'Declaration');
			const declared = declarations.some(d => d.property === '--touch-field-font-size');
			for (const { property, value } of declarations) {
				if (property !== 'font' && property !== 'font-size') continue;
				const size = value.match(/([\d.]+)(px|r?em)\b/);
				if (/!\s*important/i.test(value) ||
					(!declared && size && Number(size[1]) * (size[2] === 'px' ? 1 : 14) > 16)) {
					issues.push(source.slice(node.start, node.end));
				}
			}
		}
	}
	check(css?.children ?? []);
	return { count: fields.length, issues };
}

// scan() finds nothing in a component without one of these: every field it
// counts and every selector it flags needs one of them in the source. Parsing
// is the cost, so a file without any is skipped unparsed (BUG-5199).
const fieldMarkers = /<(?:input|textarea|select)\b|contenteditable|ProseMirror/;

it('checks field styles in the components that load app.css', () => {
	let count = 0;
	const issues: string[] = [];
	for (const file of readdirSync(src, { recursive: true, encoding: 'utf8' })) {
		if (!file.endsWith('.svelte') || file.startsWith('mcp-app' + sep)) continue;
		const source = readFileSync(join(src, file), 'utf8');
		if (!fieldMarkers.test(source)) continue;
		const result = scan(source);
		count += result.count;
		issues.push(...result.issues.map(issue => `${file} ${issue}`));
	}
	expect(count).toBeGreaterThan(200);
	expect(issues).toEqual([]);
});
