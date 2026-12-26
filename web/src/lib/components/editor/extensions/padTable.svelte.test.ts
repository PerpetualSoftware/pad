// BUG-5347: tiptap-markdown writes a table cell only when it holds text, so an image or a
// file chip alone in a cell was dropped from the stored body.
// BUG-5349: a pipe in a cell was written without its backslash, and the next load dropped
// what then went past the header.
// BUG-5352: a table stored as HTML kept its links as `data-href`, and the next load
// turned the whole table into an HTML block.
// Run through the real Editor.svelte and the headless editor the materializer uses.
import { describe, it, expect, vi, beforeAll, afterAll } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import type { Editor as TiptapEditor } from '@tiptap/core';
import { createHeadlessEditor, flushPipeline } from '#lib/collab/materializer/headless.ts';
import { toEditorMarkdown, renderMarkedWithAttachments, sanitizeMarkdownHtml } from '#lib/utils/markdown.ts';
import { storedTableHtml } from './padTable.ts';
import type { Item } from '#lib/types/index.ts';

vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		userId: 'user-1',
		user: { id: 'user-1', role: 'member' },
		identityEpoch: 0,
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));

vi.mock('#lib/api/client.ts', () => ({
	api: {
		server: { capabilities: () => new Promise(() => {}) },
		attachments: {
			downloadUrl: (ws: string, id: string) => `/api/v1/workspaces/${ws}/attachments/${id}`,
			transform: vi.fn(),
			upload: vi.fn(),
		},
		items: { list: vi.fn(async () => []) },
	},
}));

const { default: BodyEditor } = await import('../Editor.svelte');
const { page } = await import('$app/state');

const IMAGE = '![shot](pad-attachment:0b1f3c9e-1d2a-4e5f-8a9b-0c1d2e3f4a5b)';
const CHIP = '[report.pdf](pad-attachment:5c6d7e8f-9a0b-4c1d-8e2f-3a4b5c6d7e8f)';
const table = (head: string, ...rows: string[]) => [head, '| --- | --- |', ...rows].join('\n');

const kept: Array<[string, string]> = [
	['an image alone in a cell', table('| a | b |', `| ${IMAGE} | t |`)],
	['a file chip alone in a cell', table('| a | b |', `| t | ${CHIP} |`)],
	['an image alone in a header cell', table(`| ${IMAGE} | b |`, '| 1 | 2 |')],
	['two images in one cell', table('| a | b |', `| ${IMAGE} ${IMAGE} | t |`)],
	['an image beside text', table('| a | b |', `| ${IMAGE} hi | t |`)],
	['text only', table('| a | b |', '| 1 | 2 |')],
	['an empty cell', table('| a | b |', '|  | 2 |')],
];

const UUID = '0b1f3c9e-1d2a-4e5f-8a9b-0c1d2e3f4a5b';

// Stored as written: both saves give the body back.
const stable: Array<[string, string]> = [
	['text', table('| a | b |', '| a\\|b | t |')],
	['text in the header row', table('| a\\|b | t |', '| 1 | 2 |')],
	['several, in the last cell', table('| a | b |', '| t | a \\| b \\| c |')],
	['a cell that is only a pipe', table('| a | b |', '| \\| | t |')],
	['a backslash before the pipe', table('| a | b |', '| a\\\\\\|b | t |')],
	['bold text', table('| a | b |', '| **a\\|b** | t |')],
	['inline code', table('| a | b |', '| `a\\|b` | t |')],
	['inline code in the header row', table('| `a\\|b` | t |', '| 1 | 2 |')],
	['a link text, and a pipe the link target holds encoded', table('| a | b |', '| [a\\|b](https://x.test/?q=1%7C2) | t |')],
	['an image name', table('| a | b |', `| ![a\\|b](pad-attachment:${UUID}) | t |`)],
	['a file name', table('| a | b |', `| [a\\|b.pdf](pad-attachment:${UUID}) | t |`)],
	['a short row', table('| a | b |', '| 1 |  |')],
	['cells that open and close brackets', table('| a | b |', '| `[[` | `]]` |')],
	['brackets around an escaped pipe, across cells', table('| a | b |', '| `[[ x\\|y` | `]]` |')],
	['a pipe outside a table', 'a|b and `c|d`'],
];

// Rows longer than their header: the text past the last column stays in the last cell.
const long: Array<[string, string, string]> = [
	['one cell too long', '| a | b | c |', '| a | b \\| c |'],
	['several cells too long', '| a | b | c | d |', '| a | b \\| c \\| d |'],
	['an escaped pipe before the long part', '| x\\|y | b | c |', '| x\\|y | b \\| c |'],
	['an escaped pipe in the long part', '| a | b | c\\|d |', '| a | b \\| c\\|d |'],
	['an empty cell in the long part', '| a | b |  | d |', '| a | b \\| \\| d |'],
	['no outer pipes', 'a | b | c', '| a | b \\| c |'],
	['inline code across the pipe', '| a | `b|c` |', '| a | `b\\|c` |'],
	['an attachment past the end', `| a | b | ![s](pad-attachment:${UUID}) |`, `| a | b \\| ![s](pad-attachment:${UUID}) |`],
	['a trailing empty cell', '| a | b | |', '| a | b |'],
	['a row that is too short', '| a |', '| a |  |'],
];

const item = (n: number, title: string) =>
	({ id: `i${n}`, slug: `s${n}`, title, item_number: n, collection_prefix: 'TASK', collection_slug: 'tasks' }) as unknown as Item;
const items = [item(1, 'Plain title'), item(2, 'Either|or')];

const wiki: Array<[string, string, string?]> = [
	['with a label', '| [[TASK-1|Label]] | t |'],
	['with a pipe in its label', '| [[TASK-1|a\\|b]] | t |'],
	['to an item with a pipe in its title', '| [[TASK-2]] | t |'],
	['to another workspace, with a label', '| [[other::TASK-9|Label]] | t |'],
	['to an unknown item, with a label', '| [[TASK-99|Label]] | t |'],
	['to an unknown item, label escaped', '| [[TASK-99\\|Label]] | t |', '| [[TASK-99|Label]] | t |'],
];

const HREF = 'https://x.test/?a=1&b=2';
const LINK = '<a href="https://x.test/?a=1&amp;b=2">site</a>';
const htmlTable = (cell: string, attrs = '') => `<table><tr><th><p>h1</p></th><th><p>h2</p></th></tr><tr><td${attrs}>${cell}</td>${attrs ? '' : '<td><p>t</p></td>'}</tr></table>`;
const span = (inner: string) => htmlTable(`<p>${inner}</p>`, ' colspan="2"');

// Tables Markdown cannot express, each holding a link to HREF.
const linked: Array<[string, string]> = [
	['a merged cell', span(LINK)],
	['two paragraphs in a cell', htmlTable(`<p>one</p><p>${LINK}</p>`)],
	['a list in a cell', htmlTable(`<ul><li><p>one</p></li><li><p>${LINK}</p></li></ul>`)],
];

describe('table cells survive a save (BUG-5347, BUG-5349)', () => {
	const editors: Record<string, TiptapEditor> = {};
	let target: HTMLElement;
	let instance: Record<string, unknown>;

	beforeAll(() => {
		page.params.workspace = 'ws';
		target = document.body.appendChild(document.createElement('div'));
		instance = mount(BodyEditor, {
			target,
			props: {
				content: '',
				itemId: 'item-table',
				hostToken: 'pad-table',
				onEditor: (e: TiptapEditor) => {
					editors.live = e;
				},
			},
		}) as Record<string, unknown>;
		flushSync();
		editors.headless = createHeadlessEditor();
	});

	afterAll(() => {
		editors.headless?.destroy();
		unmount(instance);
		target.remove();
	});

	function roundTrip(which: string, markdown: string): string {
		editors[which].commands.setContent(markdown);
		return (editors[which].storage as any).markdown.getMarkdown();
	}

	// Without the empty paragraph the live editor keeps after a table.
	const topNodes = (which: string) =>
		editors[which].state.doc.children.filter((node) => node.type.name !== 'paragraph' || node.childCount > 0).map((node) => node.type.name);

	function links(which: string): Array<Record<string, unknown>> {
		const found: Array<Record<string, unknown>> = [];
		editors[which].state.doc.descendants((node) => {
			const link = node.marks.find((m) => m.type.name === 'link');
			if (link) found.push({ text: node.text, href: link.attrs.href, title: link.attrs.title });
		});
		return found;
	}

	for (const which of ['live', 'headless']) {
		for (const [name, body] of linked) {
			it(`${which}: keeps a link in a table stored as HTML: ${name}`, () => {
				const first = roundTrip(which, body).trimEnd();
				expect(first).toMatch(/^<table/);
				expect(first).toContain(' href="https://x.test/?a=1&amp;b=2">site</a>');
				expect(first).not.toContain('data-href');
				expect(roundTrip(which, first).trimEnd()).toBe(first);
				expect(topNodes(which)).toEqual(['table']);
				expect(links(which)).toEqual([{ text: 'site', href: HREF, title: null }]);
			});
		}

		it(`${which}: loads a stored data-href as a link and saves it as an href`, () => {
			const stored = span('<a class="editor-link" title="tip" data-href="https://x.test/?a=1&amp;b=2">site</a>');
			const first = roundTrip(which, stored).trimEnd();
			expect(topNodes(which)).toEqual(['table']);
			expect(links(which)).toEqual([{ text: 'site', href: HREF, title: 'tip' }]);
			expect(first).toContain('<a class="editor-link" title="tip" href="https://x.test/?a=1&amp;b=2">site</a>');
			expect(roundTrip(which, first).trimEnd()).toBe(first);
		});

		it(`${which}: keeps a link whose title holds an angle bracket and a quote`, () => {
			const first = roundTrip(which, span('<a href="https://x.test/" title="a &gt; &quot;b&quot;">site</a>')).trimEnd();
			expect(first).toContain(' href="https://x.test/">site</a>');
			expect(first).not.toContain('data-href');
			expect(roundTrip(which, first).trimEnd()).toBe(first);
			expect(topNodes(which)).toEqual(['table']);
			expect(links(which)).toEqual([{ text: 'site', href: 'https://x.test/', title: 'a > "b"' }]);
		});

		it(`${which}: leaves cell text that reads like a data-href as typed`, () => {
			const cell = `<p>x data-href="x"</p><p>&lt;a data-href="x"&gt;</p><p>${LINK}</p>`;
			const first = roundTrip(which, htmlTable(cell)).trimEnd();
			expect(first).toContain('<p>x data-href="x"</p><p>&lt;a data-href="x"&gt;</p>');
			expect(first).toContain(' href="https://x.test/?a=1&amp;b=2">site</a>');
			expect(roundTrip(which, first).trimEnd()).toBe(first);
			expect(topNodes(which)).toEqual(['table']);
			expect(editors[which].state.doc.textContent).toBe('h1h2x data-href="x"<a data-href="x">sitet');
		});

		it(`${which}: rewrites only the table, not the text before it`, () => {
			const before = '`<a data-href="x">`';
			for (const [open, body] of [
				['', `${before}\n\n${span(LINK)}`],
				['> ', `> ${before}\n>\n> ${span(LINK)}`],
			]) {
				const first = roundTrip(which, body).trimEnd();
				expect(first.startsWith(`${open}${before}\n`)).toBe(true);
				expect(first).toContain(' href="https://x.test/?a=1&amp;b=2">site</a>');
			}
		});

		it(`${which}: a stored data-href with a script address is no link, and its text stays`, () => {
			const first = roundTrip(which, span('<a data-href="javascript:alert(1)">site</a>')).trimEnd();
			expect(topNodes(which)).toEqual(['table']);
			expect(links(which)).toEqual([]);
			expect(editors[which].state.doc.textContent).toBe('h1h2site');
			expect(first).not.toContain('javascript');
		});

		it(`${which}: an href wins over a data-href`, () => {
			roundTrip(which, span('<a data-href="https://other.test/" href="https://x.test/">site</a>'));
			expect(topNodes(which)).toEqual(['table']);
			expect(links(which)).toEqual([{ text: 'site', href: 'https://x.test/', title: null }]);
			roundTrip(which, span('<a data-href="https://other.test/" href="javascript:alert(1)">site</a>'));
			expect(links(which)).toEqual([]);
		});

		it(`${which}: CONTROL: the editor's own anchor has a data-href and no href`, () => {
			editors[which].commands.setContent(span(LINK));
			const host = document.createElement('div');
			host.innerHTML = editors[which].getHTML();
			const anchors = [host.querySelector('td a')!];
			if (which === 'live') anchors.push(editors.live.view.dom.querySelector('td a')!);
			for (const anchor of anchors) {
				expect(anchor.getAttribute('data-href')).toBe(HREF);
				expect(anchor.hasAttribute('href')).toBe(false);
			}
		});

		it(`${which}: the read-only view shows the stored table's link, sanitized`, () => {
			const show = (body: string) => {
				const host = document.createElement('div');
				host.innerHTML = sanitizeMarkdownHtml(renderMarkedWithAttachments(body, { resolver: () => null, workspaceSlug: 'ws' }));
				return host.querySelector('table a')!;
			};
			const stored = roundTrip(which, span(LINK));
			expect(show(stored).getAttribute('href')).toBe(HREF);
			expect(show(stored).textContent).toBe('site');
			const bad = show(stored.replace('https://x.test/?a=1&amp;b=2', 'javascript:alert(1)'));
			expect(bad.textContent).toBe('site');
			expect(bad.hasAttribute('href')).toBe(false);
		});

		for (const [name, body] of kept) {
			it(`${which}: ${name}`, () => {
				expect(roundTrip(which, body).trimEnd()).toBe(body);
			});
		}

		for (const [name, body] of stable) {
			it(`${which}: keeps a pipe through two saves: ${name}`, () => {
				const first = roundTrip(which, body).trimEnd();
				expect(first).toBe(body);
				expect(roundTrip(which, first).trimEnd()).toBe(body);
			});
		}

		for (const [name, row, saved] of long) {
			it(`${which}: loses no text of a row: ${name}`, () => {
				const first = roundTrip(which, table('| h1 | h2 |', row, '| 1 | 2 |')).trimEnd();
				expect(first).toBe(table('| h1 | h2 |', saved, '| 1 | 2 |'));
				expect(roundTrip(which, first).trimEnd()).toBe(first);
			});
		}

		it(`${which}: loses no text of a long row in a quote`, () => {
			const body = (row: string) => ['> | h1 | h2 |', '> | --- | --- |', `> ${row}`].join('\n');
			const first = roundTrip(which, body('| a | b | c |')).trimEnd();
			expect(first).toBe(body('| a | b \\| c |'));
			expect(roundTrip(which, first).trimEnd()).toBe(first);
		});

		it(`${which}: escapes a pipe in a link target set in the editor`, () => {
			const editor = editors[which];
			editor.commands.setContent(table('| a | b |', '| [x](https://x.test/) | t |'));
			editor.state.doc.descendants((node, pos) => {
				const link = node.marks.find((m) => m.type.name === 'link');
				if (link) editor.view?.dispatch?.(editor.state.tr.addMark(pos, pos + node.nodeSize, link.type.create({ ...link.attrs, href: 'https://x.test/?q=1|2' })));
			});
			const md = (editor.storage as any).markdown;
			expect(md.getMarkdown().trimEnd()).toBe(table('| a | b |', '| [x](https://x.test/?q=1\\|2) | t |'));
		});

		for (const [name, row, saved = row] of wiki) {
			it(`${which}: keeps a wiki link ${name}`, () => {
				const save = (body: string) => flushPipeline(roundTrip(which, toEditorMarkdown(body, items, 'ws', 'me')), items).trimEnd();
				const first = save(table('| a | b |', row));
				expect(first).toBe(table('| a | b |', saved));
				expect(save(first)).toBe(first);
			});
		}

		it(`${which}: keeps a table whose header row holds a labeled link to an unknown item`, () => {
			const save = (body: string) => flushPipeline(roundTrip(which, toEditorMarkdown(body, items, 'ws', 'me')), items).trimEnd();
			const body = `Intro\n\n${table('| [[TASK-99|Label]] | [[other::TASK-9|x]] |', '| 1 | [[TASK-98|Other]] |')}`;
			expect(save(body)).toBe(body);
			expect(save(body.replace('99|', '99\\|'))).toBe(body);
			editors[which].commands.setContent(toEditorMarkdown(body, [], 'ws', 'me'));
			expect(editors[which].state.doc.textContent).toBe('Intro[[TASK-99|Label]][[other::TASK-9|x]]1[[TASK-98|Other]]');
			expect(editors[which].state.doc.child(1).type.name).toBe('table');
		});

		for (const [name, first, rest] of [
			['quote', '> ', '> '],
			['list item', '- ', '  '],
		]) {
			it(`${which}: loads a table with a labeled link to an unknown item in its header row, in a ${name}`, () => {
				const lines = table('| [[TASK-99|Label]] | b |', '| 1 | 2 |').split('\n');
				editors[which].commands.setContent(lines.map((line, i) => (i ? rest : first) + line).join('\n'));
				let cells: string[] = [];
				editors[which].state.doc.descendants((node) => {
					if (node.type.name === 'table') cells = node.children.flatMap((row) => row.children.map((cell) => cell.textContent));
				});
				expect(cells).toEqual(['[[TASK-99|Label]]', 'b', '1', '2']);
			});
		}

		it(`${which}: loads a table directly under a line of text`, () => {
			const first = roundTrip(which, `Intro\n${table('| a | b |', '| 1 | 2 |')}`).trimEnd();
			expect(topNodes(which)).toEqual(['paragraph', 'table']);
			expect(first).toBe(`Intro\n\n${table('| a | b |', '| 1 | 2 |')}`);
		});

		it(`${which}: copies the body for a labeled link only where a delimiter row follows (BUG-5354)`, () => {
			const { block } = (editors[which].storage as any).markdown.parser.md;
			let writes = 0;
			class CountingState extends block.State {
				get src() {
					return this.text;
				}
				set src(value: string) {
					writes++;
					this.text = value;
				}
			}
			const count = (body: string) => {
				writes = 0;
				block.State = CountingState;
				try {
					editors[which].commands.setContent(body);
				} finally {
					delete block.State;
				}
				return writes;
			};
			const line = 'see [[TASK-99|Label]]';
			const lines = (n: number) => Array(n).fill(line).join('\n');
			const plain = count('text');
			expect(plain).toBeGreaterThan(0);
			expect(count(lines(50))).toBe(plain);
			expect(count(`> ${line}\n> ${line}`)).toBe(plain);
			expect(count(`${line}\n|  |`)).toBe(plain);
			// The body is changed and put back where the next line can be a delimiter row.
			expect(count(table('| [[TASK-99|Label]] | b |', '| 1 | 2 |'))).toBeGreaterThan(plain);
		});

		it(`${which}: a list in a cell is stored as HTML, its text and image included`, () => {
			const cell = `<ul><li><p>one</p></li><li><p><img src="pad-attachment:${UUID}" alt="shot"></p></li></ul>`;
			const html = `<table><tr><th><p>h1</p></th><th><p>h2</p></th></tr><tr><td>${cell}</td><td><p>t</p></td></tr></table>`;
			const first = roundTrip(which, html).trimEnd();
			expect(first).toMatch(/^<table[\s\S]*<li><p>one<\/p><\/li>[\s\S]*0b1f3c9e[\s\S]*<p>t<\/p>[\s\S]*<\/table>$/);
			expect(roundTrip(which, first).trimEnd()).toBe(first);
		});

		it(`${which}: a table with a span is stored as HTML`, () => {
			const html = '<table><tr><th><p>h1</p></th><th><p>h2</p></th></tr><tr><td colspan="2"><p>wide</p></td></tr></table>';
			const first = roundTrip(which, html).trimEnd();
			expect(first).toMatch(/^<table[\s\S]*<td colspan="2"[^>]*><p>wide<\/p><\/td>[\s\S]*<\/table>$/);
			expect(roundTrip(which, first).trimEnd()).toBe(first);
		});

		it(`${which}: a cell holding only a line break stays empty`, () => {
			expect(roundTrip(which, table('| a | b |', '| <br> | 2 |')).trimEnd()).toBe(table('| a | b |', '|  | 2 |'));
		});

		it(`${which}: a table markdown cannot express is still stored as HTML, image included`, () => {
			const out = roundTrip(which, `<table><tr><td><p>one</p><p>two</p></td><td><img src="pad-attachment:0b1f3c9e-1d2a-4e5f-8a9b-0c1d2e3f4a5b" alt="shot"></td></tr></table>\n\nafter`);
			expect(out).toMatch(/^<table[\s\S]*<p>one<\/p><p>two<\/p>[\s\S]*0b1f3c9e-1d2a-4e5f-8a9b-0c1d2e3f4a5b[\s\S]*<\/table>\n\nafter$/);
		});
	}
});

describe('storedTableHtml (BUG-5352)', () => {
	// The server's DOM writes `<` and `>` in an attribute unescaped, where jsdom escapes them.
	const bare = '<table><tr><td colspan="2"><p><a class="c" title="a > b <a data-href=" data-href="https://x.test/">x</a></p></td></tr></table>';

	it('walks whole attributes, and escapes the angle brackets in them', () => {
		expect(storedTableHtml(bare)).toBe(
			'<table><tr><td colspan="2"><p><a class="c" title="a &gt; b &lt;a data-href=" href="https://x.test/">x</a></p></td></tr></table>'
		);
	});

	it('writes a table that loads as a table, its link title whole', () => {
		const editor = createHeadlessEditor();
		try {
			editor.commands.setContent(storedTableHtml(bare));
			expect(editor.state.doc.child(0).type.name).toBe('table');
			let title: unknown;
			editor.state.doc.descendants((node) => {
				title ??= node.marks.find((m) => m.type.name === 'link')?.attrs.title;
			});
			expect(title).toBe('a > b <a data-href=');
		} finally {
			editor.destroy();
		}
	});

	it('changes nothing else: text, other tags, an attribute value that reads like one', () => {
		const same = '<div data-href="d"></div>&lt;a data-href="x"&gt; data-href="x"<a title=" data-href=">y</a><br>';
		expect(storedTableHtml(same)).toBe(same);
	});
});
