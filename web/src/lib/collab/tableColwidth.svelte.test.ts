import { expect, it } from 'vitest';
import * as Y from 'yjs';
import { Editor } from '@tiptap/core';
import Collaboration from '@tiptap/extension-collaboration';
import { headlessExtensions } from './materializer/headless';

// A node the schema refuses is deleted from the shared document. Tables stored before
// @tiptap/extension-table 3.35.3 can have widths that it refuses.
it.each([
	['NaN', [NaN]],
	['negative', [-5]],
	['text', '120'],
])('keeps the cells of a stored table whose column width is %s', async (_name, colwidth) => {
	const doc = new Y.Doc();
	const row = new Y.XmlElement('tableRow');
	for (const [type, text] of [['tableHeader', 'first'], ['tableCell', 'second']]) {
		const cell = new Y.XmlElement(type);
		cell.setAttribute('colwidth', colwidth as never);
		const paragraph = new Y.XmlElement('paragraph');
		paragraph.insert(0, [new Y.XmlText(text)]);
		cell.insert(0, [paragraph]);
		row.push([cell]);
	}
	const table = new Y.XmlElement('table');
	table.insert(0, [row]);
	doc.getXmlFragment('default').insert(0, [table]);

	const editor = new Editor({
		element: document.createElement('div'),
		extensions: [...headlessExtensions(), Collaboration.configure({ document: doc, field: 'default' })],
	});
	try {
		await new Promise((resolve) => setTimeout(resolve, 20));
		const shared = doc.getXmlFragment('default').toString();
		expect(shared).toContain('first');
		expect(shared).toContain('second');
	} finally {
		editor.destroy();
	}
});
