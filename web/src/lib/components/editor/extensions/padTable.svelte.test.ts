// BUG-5347: tiptap-markdown writes a table cell only when it holds text, so an image or a
// file chip alone in a cell was dropped from the stored body.
// BUG-5349: a pipe in a cell was written without its backslash, and the next load dropped
// what then went past the header.
// Run through the real Editor.svelte and the headless editor the materializer uses.
import { describe, it, expect, vi, beforeAll, afterAll } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import type { Editor as TiptapEditor } from '@tiptap/core';
import { createHeadlessEditor, flushPipeline } from '#lib/collab/materializer/headless.ts';
import { toEditorMarkdown } from '#lib/utils/markdown.ts';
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

	for (const which of ['live', 'headless']) {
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
