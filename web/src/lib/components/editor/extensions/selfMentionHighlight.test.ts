// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import { Markdown } from 'tiptap-markdown';
import { SelfMentionHighlight, selfMentionKey } from './selfMentionHighlight';

// TASK-5031: the viewer's own @mentions are highlighted in the body editor by
// decoration only; the persisted document and schema must not move.

const BODY = 'Hey @alice, see `@alice` and @bob.\n\n```\n@alice in a block\n```\n\n[@alice](https://x.io) done';

let editors: Editor[] = [];
afterEach(() => {
	for (const e of editors) e.destroy();
	editors = [];
});

function mount(withExt: boolean, user = { name: 'alice' }): Editor {
	const element = document.createElement('div');
	document.body.appendChild(element);
	const e = new Editor({
		element,
		extensions: [
			StarterKit,
			Markdown.configure({ html: true }),
			...(withExt ? [SelfMentionHighlight.configure({ getUsername: () => user.name })] : [])
		],
		content: BODY
	});
	editors.push(e);
	return e;
}

const marks = (e: Editor) => Array.from(e.view.dom.querySelectorAll('.mention-self'));

describe('SelfMentionHighlight', () => {
	it('highlights the one plain mention, not inline code, a code block or a link', () => {
		const e = mount(true);
		const found = marks(e);
		expect(found.map((m) => m.textContent)).toEqual(['@alice']);
		expect(found[0].closest('code, pre, a')).toBeNull();
	});

	it('adds no node or mark: getJSON and schema names are identical with and without it', () => {
		const a = mount(true);
		const b = mount(false);
		expect(a.getJSON()).toEqual(b.getJSON());
		expect(Object.keys(a.schema.nodes).sort()).toEqual(Object.keys(b.schema.nodes).sort());
		expect(Object.keys(a.schema.marks).sort()).toEqual(Object.keys(b.schema.marks).sort());
		expect(marks(b)).toHaveLength(0);
	});

	it('a username switch plus the meta dispatch rebuilds the highlights', () => {
		const user = { name: 'alice' };
		const e = mount(true, user);
		expect(marks(e)).toHaveLength(1);
		user.name = 'carol';
		e.view.dispatch(e.state.tr.setMeta(selfMentionKey, true));
		expect(marks(e)).toHaveLength(0);
		user.name = 'bob';
		e.view.dispatch(e.state.tr.setMeta(selfMentionKey, true));
		expect(marks(e).map((m) => m.textContent)).toEqual(['@bob']);
	});

	it('follows typing', () => {
		const e = mount(true, { name: 'carol' });
		expect(marks(e)).toHaveLength(0);
		e.commands.insertContentAt(1, 'hi @carol ');
		expect(marks(e).map((m) => m.textContent)).toEqual(['@carol']);
	});
});
