// TASK-5298: a control whose only content is a symbol (✕, +, ☆) is announced
// by that symbol, or not at all, and a `title` does not replace it. Every such
// control needs an aria-label or aria-labelledby.
//
// Not flagged, because the markup alone does not say what they read as: content
// with a component, a render tag or a non-literal expression, and any control
// with spread attributes. Text hidden by CSS is not seen either.
import { describe, it, expect } from 'vitest';
import fs from 'node:fs';
import path from 'node:path';
import { parse } from 'svelte/compiler';

const SRC = path.resolve(__dirname, '../..');

type Node = { type: string; name?: string; start: number } & Record<string, any>;

/** The static text of an attribute, `true` for a bare one, undefined when absent or dynamic. */
function staticAttr(node: Node, name: string): string | true | undefined {
	const value = node.attributes?.find((a: Node) => a.type === 'Attribute' && a.name === name)?.value;
	if (value === undefined || value === true) return value;
	const parts: Node[] = Array.isArray(value) ? value : [value];
	const text = parts.map((p) => (p.type === 'Text' ? p.data : p.expression?.type === 'Literal' ? String(p.expression.value) : null));
	return text.includes(null) ? undefined : text.join('');
}

const has = (node: Node, name: string) => node.attributes?.some((a: Node) => a.type === 'Attribute' && a.name === name);
const isHidden = (node: Node) => [true, 'true'].includes(staticAttr(node, 'aria-hidden') as string | true);

/** Every string an expression can render, or null when that is not known. */
function literals(e: Node): string[] | null {
	const all = (...parts: Node[]) => {
		const found = parts.map(literals);
		return found.includes(null) ? null : (found as string[][]).flat();
	};
	switch (e.type) {
		case 'Literal': return [e.value === null ? '' : String(e.value)];
		case 'TemplateLiteral': {
			const inner = all(...e.expressions);
			return inner && [...e.quasis.map((q: Node) => q.value.cooked), ...inner];
		}
		case 'ConditionalExpression': return all(e.consequent, e.alternate);
		case 'LogicalExpression': return all(e.left, e.right);
		case 'BinaryExpression': return e.operator === '+' ? all(e.left, e.right) : null;
		default: return null;
	}
}

const CHILDREN = ['nodes', 'fragment', 'consequent', 'alternate', 'body', 'fallback', 'pending', 'then', 'catch'];

/** The text a node contributes to its control's name, or null when it is not known. */
function textOf(node: Node): string | null {
	switch (node.type) {
		case 'Text': return node.data;
		case 'ExpressionTag': return literals(node.expression)?.join(' ') ?? null;
		case 'Component': case 'SvelteComponent': case 'SvelteSelf': case 'RenderTag': case 'HtmlTag': case 'SlotElement': return null;
		case 'RegularElement':
			if (node.name === 'svg' || isHidden(node)) return '';
			for (const name of node.name === 'img' ? ['aria-label', 'alt'] : ['aria-label']) {
				if (!has(node, name)) continue;
				const label = staticAttr(node, name);
				return typeof label === 'string' ? label : null;
			}
	}
	const parts = CHILDREN.flatMap((k) => node[k] ?? []).map(textOf);
	return parts.includes(null) ? null : parts.join(' ');
}

/** Only symbols: at least one, and no letter or digit. Some symbols (ℹ) are letters to Unicode. */
function onlySymbols(text: string): boolean {
	return text.trim() !== '' && !/[\p{L}\p{N}]/u.test(text.replace(/\p{Extended_Pictographic}/gu, ''));
}

/** Empties script and style bodies, keeping line numbers: only the markup is read, and parsing them is most of the cost. */
const markupOnly = (source: string) =>
	source.replace(/^(<(script|style)\b(?:"[^"]*"|[^">])*>)([\s\S]*?)(<\/\2>)/gm, (_m, open, _tag, body, close) => open + body.replace(/[^\n]/g, '') + close);

/** Lines of the symbol-only controls in `source` that have no name. */
function unnamed(source: string): number[] {
	const markup = markupOnly(source);
	const out: number[] = [];
	(function visit(node: unknown) {
		if (!node || typeof node !== 'object') return;
		if (Array.isArray(node)) return node.forEach(visit);
		const n = node as Node;
		if (n.type === 'RegularElement') {
			if (isHidden(n)) return;
			const control = n.name === 'button' || n.name === 'a' || staticAttr(n, 'role') === 'button';
			const named = has(n, 'aria-label') || has(n, 'aria-labelledby') || n.attributes.some((a: Node) => a.type === 'SpreadAttribute');
			if (control && !named) {
				const text = textOf(n.fragment);
				if (text !== null && onlySymbols(text)) out.push(markup.slice(0, n.start).split('\n').length);
			}
		}
		for (const [key, child] of Object.entries(n)) if (key !== 'metadata' && key !== 'parent') visit(child);
	})(parse(markup, { modern: true }).fragment);
	return out;
}

function svelteFiles(dir: string): string[] {
	return fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
		const p = path.join(dir, e.name);
		// Test fixtures, not product markup.
		if (e.isDirectory()) return e.name === 'fixtures' || p.endsWith('items/masterFreeze') ? [] : svelteFiles(p);
		return p.endsWith('.svelte') ? [p] : [];
	});
}

describe('TASK-5298: every symbol-only control has a spoken name', () => {
	it('finds no unnamed one', () => {
		const files = svelteFiles(SRC);
		expect(files.length).toBeGreaterThan(200);
		const offenders = files.flatMap((f) => unnamed(fs.readFileSync(f, 'utf8')).map((line) => `${path.relative(SRC, f)}:${line}`));
		expect(offenders, 'a symbol (or a title beside one) is not a name: add aria-label').toEqual([]);
	}, 30_000);

	it.each([
		['a symbol', '<button>✕</button>'],
		['an entity', '<button>&#10005;</button>'],
		['a plus sign', '<button>+</button>'],
		['a symbol beside a title', '<button title="Close">×</button>'],
		['a symbol Unicode calls a letter', '<button>ℹ️</button>'],
		['a link', '<a href="/">←</a>'],
		['a role=button element', '<div role="button" tabindex="0">⋯</div>'],
		['a nested symbol', '<button><span class="icon">▸</span></button>'],
		['a conditional of two symbols', "<button>{on ? '★' : '☆'}</button>"],
		['a template literal', '<button>{`✎`}</button>'],
		['a block of symbols', '{#if a}<button>{#if b}▾{:else}▸{/if}</button>{/if}'],
		['a symbol beside hidden text', '<button>+ <span aria-hidden="true">New</span></button>'],
		['a symbol beside an svg', '<button><svg><title>Add</title></svg><span>+</span></button>'],
	])('CONTROL: flags %s', (_what, source) => {
		expect(unnamed(source)).toEqual([1]);
	});

	it('CONTROL: reports the line in the file, past a script', () => {
		expect(unnamed('<script lang="ts" generics="T extends Record<string, 1>">\n\tlet a = 1;\n</script>\n<button>✕</button>')).toEqual([4]);
	});

	it.each([
		['an aria-label', '<button aria-label="Close">✕</button>'],
		['a dynamic aria-label', '<button aria-label={name}>✕</button>'],
		['an aria-labelledby', '<button aria-labelledby="x">✕</button>'],
		['words beside a symbol', '<button>+ New</button>'],
		['a digit beside a symbol', '<button>+2</button>'],
		['words in one arm', "<button>{busy ? '…' : 'Save'}</button>"],
		['an unknown expression', '<button>📎 {count}</button>'],
		['an unknown arm', "<button>{icon || '⚡'}</button>"],
		['a component', '<button>+ <Label /></button>'],
		['a render tag', '<button>+ {@render children()}</button>'],
		['spread attributes', '<button {...rest}>✕</button>'],
		['an image with alt text', '<button>+ <img src="a.png" alt="New" /></button>'],
		['a labeled child', '<button>+ <span aria-label="New"></span></button>'],
		['only an svg', '<button title="Copy"><svg></svg></button>'],
		['no content', '<button title="Copy"></button>'],
		['a control hidden from the tree', '<button aria-hidden="true">✕</button>'],
		['a control in a hidden subtree', '<div aria-hidden="true"><button>✕</button></div>'],
		['a symbol that is not a control', '<span>✕</span>'],
	])('CONTROL: accepts %s', (_what, source) => {
		expect(unnamed(source)).toEqual([]);
	});
});
