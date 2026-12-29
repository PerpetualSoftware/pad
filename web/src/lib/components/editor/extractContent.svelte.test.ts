// What Extract moves into the new item is the selection as markdown (BUG-5521).
import { describe, it, expect, afterEach } from 'vitest';
import { Editor } from '@tiptap/core';
import { headlessExtensions } from '#lib/collab/materializer/headless.ts';
import type { Item } from '#lib/types/index.ts';
import { rangeToMarkdown } from './extractContent';

let editor: Editor | undefined;

afterEach(() => {
	editor?.destroy();
	editor = undefined;
});

/** Where `text` starts in the document. */
function find(text: string): number {
	let at = -1;
	editor!.state.doc.descendants((node, pos) => {
		if (at < 0 && node.isText && node.text!.includes(text)) at = pos + node.text!.indexOf(text);
	});
	expect(at, `"${text}" is not in the document`).toBeGreaterThan(-1);
	return at;
}

const task = { slug: 'fix-login', title: 'Fix login', item_number: 5, collection_prefix: 'TASK' } as Item;

// The editor's serializer writes a blank line between checklist items.
const cases = [
	{
		name: 'paragraphs with a named link and a checklist keep the URL, the break and both states',
		body: 'See [the guide](https://example.com/g).\n\nSecond.\n\n- [x] done\n- [ ] open',
		first: 'See',
		last: 'open',
		want: 'See [the guide](https://example.com/g).\n\nSecond.\n\n- [x] done\n\n- [ ] open',
	},
	{
		name: 'a linked phrase inside a paragraph is just the link',
		body: 'See [the guide](https://example.com/g) first.',
		first: 'the guide',
		last: 'the guide',
		want: '[the guide](https://example.com/g)',
	},
	{
		name: 'a phrase of a heading is not a heading',
		body: '## Network recovery plan',
		first: 'recovery',
		last: 'recovery',
		want: 'recovery',
	},
	{
		name: 'items inside one checklist stay a checklist',
		body: '- [ ] one\n- [x] two\n- [ ] three\n- [ ] four',
		first: 'two',
		last: 'three',
		want: '- [x] two\n\n- [ ] three',
	},
	{
		name: 'an internal link is stored as a reference',
		body: 'After [Fix login](/u/ws/tasks/TASK-5) ships.',
		first: 'After',
		last: 'ships.',
		want: 'After [[TASK-5]] ships.',
	},
];

describe('rangeToMarkdown', () => {
	it.each(cases)('$name', ({ body, first, last, want }) => {
		editor = new Editor({
			element: document.body.appendChild(document.createElement('div')),
			extensions: headlessExtensions(),
			content: body,
		});
		const { doc } = editor.state;
		expect(rangeToMarkdown(editor, doc, find(first), find(last) + last.length, [task])).toBe(want);
	});
});
