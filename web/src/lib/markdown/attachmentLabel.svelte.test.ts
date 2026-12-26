// The alt text of an embedded image is literal text: what the editor holds, what it
// stores and what the read-only view shows are the same, whatever characters it has.
// The cases are shared with internal/server/render/attachments_test.go.
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import * as Y from 'yjs';
import { Awareness } from 'y-protocols/awareness';
import type { Editor as TiptapEditor } from '@tiptap/core';
import { createHeadlessEditor, flushPipeline, materialize } from '#lib/collab/materializer/entry.ts';
import { updateFrame } from '#lib/collab/materializer/replay.ts';
import { canonicalEditorMarkdown } from '#lib/collab/canonicalMarkdown.ts';
import { createCollabFlusher, type CollabFlushContext } from '#lib/collab/collabFlush.svelte.ts';
import {
	renderMarkedWithAttachments,
	sanitizeMarkdownHtml,
	toEditorMarkdown,
	unescapeDocLinks
} from '#lib/utils/markdown.ts';
import type { AttachmentMeta } from './attachments';
import type { Item } from '#lib/types/index.ts';
import { cleanAlt, escapeAttachmentAlt, unescapeAttachmentAlt } from './attachmentLabel';

vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		userId: 'user-1',
		user: { id: 'user-1', role: 'member' },
		identityEpoch: 0,
		identityFence: () => () => true,
		onIdentityChange: () => () => {}
	}
}));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		server: { capabilities: () => new Promise(() => {}) },
		attachments: {
			downloadUrl: (ws: string, id: string) => `/api/v1/workspaces/${ws}/attachments/${id}`,
			transform: vi.fn(),
			upload: vi.fn()
		},
		items: { list: vi.fn(async () => []) }
	}
}));

const { default: BodyEditor } = await import('#lib/components/editor/Editor.svelte');
const { page } = await import('$app/state');

interface Case { name: string; alt: string; label: string; cell: string }
const CASES = JSON.parse(
	readFileSync(path.resolve(process.cwd(), '../internal/server/render/testdata/attachment_alts.json'), 'utf8')
) as Case[];
if (CASES.length < 30) throw new Error(`only ${CASES.length} cases: the shared list looks truncated`);

const UUID = '0b1f3c9e-1d2a-4e5f-8a9b-0c1d2e3f4a5b';
const image = (label: string) => `![${label}](pad-attachment:${UUID})`;
const inText = (label: string) => `Before ${image(label)} after`;
const inCell = (cell: string) => `| a | b |\n| --- | --- |\n| ${image(cell)} | t |`;
const ITEMS = [
	{ id: 'i5', slug: 'five', title: 'Five', item_number: 5, collection_prefix: 'TASK', collection_slug: 'tasks' }
] as unknown as Item[];

// Labels as they were stored before `<`, a backtick and a backslash were escaped.
const OLD: Array<[string, string, string]> = [
	['less than', 'a < b', 'a < b'],
	['a tag', 'a <b>c</b>', 'a <b>c</b>'],
	['backticks', 'run `ls` now', 'run `ls` now'],
	['one backtick', 'a`b', 'a`b'],
	['a backslash', 'C:\\temp\\x.png', 'C:\\temp\\x.png'],
	['an escaped bracket', 'a\\]b', 'a]b']
];

/** The alt the read-only view shows; its fallback name stands for an empty one. */
function shownAlt(markdown: string): string | null | undefined {
	const meta = { id: UUID, filename: 'file name', mime_type: 'image/png', size_bytes: 9 } as AttachmentMeta;
	const host = document.createElement('div');
	host.innerHTML = sanitizeMarkdownHtml(
		renderMarkedWithAttachments(markdown, { resolver: () => meta, workspaceSlug: 'ws' })
	);
	expect(host.querySelectorAll('img')).toHaveLength(1);
	return host.querySelector('img')?.getAttribute('alt');
}

function open(props: Record<string, unknown>) {
	let editor!: TiptapEditor;
	const target = document.body.appendChild(document.createElement('div'));
	const instance = mount(BodyEditor, {
		target,
		props: { content: '', itemId: 'item-alt', hostToken: 'alt', onEditor: (e: TiptapEditor) => (editor = e), ...props }
	});
	flushSync();
	return { editor, close: () => { unmount(instance); target.remove(); } };
}
const markdownOf = (editor: TiptapEditor) =>
	((editor.storage as any).markdown.getMarkdown() as string).trimEnd();
function altsOf(editor: TiptapEditor): unknown[] {
	const alts: unknown[] = [];
	editor.state.doc.descendants((node) => {
		if (node.type.name === 'attachmentImage') alts.push(node.attrs.alt);
	});
	return alts;
}

beforeAll(() => { page.params.workspace = 'ws'; });

describe('the label functions', () => {
	it.each(CASES)('$name', ({ alt, label, cell }) => {
		expect(escapeAttachmentAlt(alt)).toBe(label);
		expect(unescapeAttachmentAlt(label)).toBe(alt);
		expect(unescapeAttachmentAlt(cell)).toBe(alt);
	});

	it('writes a line break as a space', () => {
		expect(escapeAttachmentAlt('a\nb\r\n\r\nc')).toBe('a b c');
	});

	it('leaves a backslash before a letter alone', () => {
		expect(unescapeAttachmentAlt('C:\\temp')).toBe('C:\\temp');
	});

	it.each([
		['  a \n\t b  ', 'a b'],
		['see [[TASK-5]]', 'see [TASK-5]'],
		['[[[x]]]', '[x]'],
		['[x]', '[x]'],
		[' \n ', '']
	])('cleans typed text %j', (typed, clean) => {
		expect(cleanAlt(typed)).toBe(clean);
	});
});

describe('the alt text survives a save and a reload', () => {
	const editors: Record<string, TiptapEditor> = {};
	let live: ReturnType<typeof open>;

	beforeAll(() => {
		live = open({});
		editors.live = live.editor;
		editors.headless = createHeadlessEditor();
	});
	afterAll(() => {
		editors.headless.destroy();
		live.close();
	});

	/** Load `stored` as an item is loaded, and save it as the body is saved. */
	function reload(which: string, stored: string): string {
		editors[which].commands.setContent(toEditorMarkdown(stored, ITEMS, 'ws', 'me'));
		return flushPipeline(markdownOf(editors[which]), ITEMS);
	}

	for (const which of ['live', 'headless']) {
		describe.each(CASES)(`${which}: $name`, ({ alt, label, cell }) => {
			it('in text', () => {
				const type = editors[which].schema.nodes;
				const doc = type.doc.create(null, type.paragraph.create(null, [
					editors[which].schema.text('Before '),
					type.attachmentImage.create({ uuid: UUID, alt }),
					editors[which].schema.text(' after')
				]));
				const saved = (editors[which].storage as any).markdown.serializer.serialize(doc);
				expect(saved).toBe(inText(label));
				expect(reload(which, saved)).toBe(saved);
				expect(altsOf(editors[which])).toEqual([alt]);
			});

			it('in a table, whose columns stay', () => {
				const saved = inCell(cell);
				expect(reload(which, saved)).toBe(saved);
				expect(altsOf(editors[which])).toEqual([alt]);
				const row = editors[which].state.doc.child(0).child(1);
				expect(row.childCount).toBe(2);
				expect(row.child(1).textContent).toBe('t');
			});
		});

		it.each(OLD)(`${which}: an old label with %s keeps its meaning when the body is rewritten`, (_name, old, alt) => {
			for (const wrap of [inText, inCell]) {
				const saved = reload(which, wrap(old));
				expect(altsOf(editors[which])).toEqual([alt]);
				// The read-only view never took a label with a lone backtick for an image.
				if (old !== 'a`b') expect(shownAlt(wrap(old))).toBe(alt);
				expect(shownAlt(saved)).toBe(alt);
				expect(reload(which, saved)).toBe(saved);
			}
		});

		it(`${which}: leaves an image that is not an attachment to Markdown`, () => {
			const html = (editors[which].storage as any).markdown.parser.md.render('![*a* `b`](https://example.com/x.png)');
			expect(html).toContain('alt="a "');
			expect(html).not.toContain('*');
		});

		it(`${which}: puts no markup of its own into the page`, () => {
			const html = (editors[which].storage as any).markdown.parser.md.render(image('\\" onerror="x" \\<i>'));
			expect(html).toContain('alt="&quot; onerror=&quot;x&quot; &lt;i&gt;"');
		});
	}

	it.each(CASES)('the read-only view shows it: $name', ({ alt, label, cell }) => {
		expect(shownAlt(inText(label))).toBe(alt || 'file name');
		expect(shownAlt(inCell(cell))).toBe(alt || 'file name');
	});
});

describe('with collaboration', () => {
	const body = [...CASES.map((c) => inText(c.label)), `| a | b |\n| --- | --- |\n${CASES.map((c) => `| ${image(c.cell)} | t |`).join('\n')}`].join('\n\n');

	it('the materializer writes the text the editor writes', () => {
		const ydoc = new Y.Doc();
		const { editor, close } = open({ ydoc, awareness: new Awareness(ydoc), collabUser: { name: 'T', color: '#123456' } });
		try {
			editor.commands.setContent(body);
			const rows = [Buffer.from(updateFrame(Y.encodeStateAsUpdate(ydoc))).toString('base64')];
			expect(altsOf(editor)).toEqual([...CASES, ...CASES].map((c) => c.alt));
			expect(markdownOf(editor)).toBe(body);
			expect(materialize(JSON.stringify({ rows, link_index: [], workspace_slug: 'ws' })).trimEnd()).toBe(body);
		} finally {
			close();
		}
	});
});

describe('opening an item with an old label', () => {
	const body = OLD.map(([, old]) => inText(old)).join('\n\n');

	it('sends nothing with collaboration, even when a save is owed', async () => {
		const ydoc = new Y.Doc();
		const { editor, close } = open({ ydoc, awareness: new Awareness(ydoc), collabUser: { name: 'T', color: '#123456' } });
		const save = vi.fn(async () => 'flushed' as const);
		const flusher = createCollabFlusher({
			isRecovering: () => false,
			normalize: unescapeDocLinks,
			serialize: (markdown) => flushPipeline(markdown, ITEMS),
			readEditorMarkdown: () => (editor.storage as any).markdown.getMarkdown(),
			isActiveItem: () => true,
			canonicalize: (markdown) => canonicalEditorMarkdown(editor, markdown),
			canonicalizeFlat: (markdown) => canonicalEditorMarkdown(editor, markdown, { flatSoftBreaks: true }),
			save
		});
		try {
			const seedMd = toEditorMarkdown(body, ITEMS, 'ws', 'me');
			editor.commands.setContent(seedMd);
			const ctx: CollabFlushContext = { wsSlug: 'ws', itemId: 'item-alt', baseline: body, seedMd };
			flusher.noteOwed('item-alt');
			expect(markdownOf(editor)).not.toBe(body);
			expect(await flusher.flushAndWait(ctx)).toBe('deduped');
			expect(save).not.toHaveBeenCalled();

			// The control: an edit elsewhere is saved, and every label still means the same.
			editor.commands.insertContentAt(editor.state.doc.content.size, { type: 'paragraph', content: [{ type: 'text', text: 'edited' }] });
			expect(await flusher.flushAndWait(ctx)).toBe('flushed');
			expect(altsOf(editor)).toEqual(OLD.map(([, , alt]) => alt));
		} finally {
			close();
		}
	});

	it('reports no change without collaboration', () => {
		const heard = { onUpdate: vi.fn(), onDirty: vi.fn(), onLocalChange: vi.fn() };
		vi.useFakeTimers();
		try {
			const { editor, close } = open({ content: body, ...heard });
			expect(altsOf(editor)).toEqual(OLD.map(([, , alt]) => alt));
			vi.advanceTimersByTime(10_000);
			close();
			vi.advanceTimersByTime(10_000);
		} finally {
			vi.useRealTimers();
		}
		for (const fn of Object.values(heard)) expect(fn).not.toHaveBeenCalled();
	});
});
