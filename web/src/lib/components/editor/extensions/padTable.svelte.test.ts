// BUG-5347: tiptap-markdown writes a table cell only when it holds text, so an image or a
// file chip alone in a cell was dropped from the stored body. Run through the real
// Editor.svelte and the headless editor the materializer uses.
import { describe, it, expect, vi, beforeAll, afterAll } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import type { Editor as TiptapEditor } from '@tiptap/core';
import { createHeadlessEditor } from '#lib/collab/materializer/headless.ts';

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

describe('attachments in table cells survive a save (BUG-5347)', () => {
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

		it(`${which}: a cell holding only a line break stays empty`, () => {
			expect(roundTrip(which, table('| a | b |', '| <br> | 2 |')).trimEnd()).toBe(table('| a | b |', '|  | 2 |'));
		});

		it(`${which}: a table markdown cannot express is still stored as HTML, image included`, () => {
			const out = roundTrip(which, `<table><tr><td><p>one</p><p>two</p></td><td><img src="pad-attachment:0b1f3c9e-1d2a-4e5f-8a9b-0c1d2e3f4a5b" alt="shot"></td></tr></table>\n\nafter`);
			expect(out).toMatch(/^<table[\s\S]*<p>one<\/p><p>two<\/p>[\s\S]*0b1f3c9e-1d2a-4e5f-8a9b-0c1d2e3f4a5b[\s\S]*<\/table>\n\nafter$/);
		});
	}
});
