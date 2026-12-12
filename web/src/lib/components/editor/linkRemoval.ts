import { getMarkRange, type Editor, type EditorEvents, type Range } from '@tiptap/core';
import { compareRelativePositions } from 'yjs';
import {
	absolutePositionToRelativePosition,
	relativePositionToAbsolutePosition,
	ySyncPluginKey,
} from '@tiptap/y-tiptap';

const changed = "Couldn't restore the link: the text has changed.";

function trackRange(editor: Editor, { from, to }: Range) {
	const binding = ySyncPluginKey.getState(editor.state)?.binding;
	if (binding) {
		// Remote updates replace the whole document. Yjs positions stick to the
		// character on the left, so anchor both ends inside the former link.
		const { doc, type, mapping } = binding;
		const first = absolutePositionToRelativePosition(from + 1, type, mapping);
		const last = absolutePositionToRelativePosition(to, type, mapping);
		return {
			resolve() {
				const start = relativePositionToAbsolutePosition(doc, type, first, mapping);
				const end = relativePositionToAbsolutePosition(doc, type, last, mapping);
				if (start === null || end === null || start < 1) return null;
				// A deleted first character resolves just after its neighbor.
				// Subtracting one would then capture that neighbor, even if it looks identical.
				if (!compareRelativePositions(first, absolutePositionToRelativePosition(start, type, mapping))) return null;
				return { from: start - 1, to: end };
			},
			dispose() {},
		};
	}

	function map({ transaction, appendedTransactions }: EditorEvents['transaction']) {
		for (const tr of [transaction, ...appendedTransactions]) {
			from = tr.mapping.map(from, 1);
			to = tr.mapping.map(to, -1);
		}
	}
	function dispose() {
		editor.off('transaction', map);
		editor.off('destroy', dispose);
	}
	editor.on('transaction', map);
	editor.on('destroy', dispose);
	return { resolve: () => ({ from, to }), dispose };
}

/** Remove the link at the caret and track just that text while Undo is available. */
export function removeLink(editor: Editor) {
	if (editor.isDestroyed || !editor.isEditable) return;
	const { doc, selection, schema } = editor.state;
	if (!selection.empty) return;
	const type = schema.marks.link;
	const attrs = type.isInSet(selection.$from.marks())?.attrs;
	const range = getMarkRange(selection.$from, type, attrs);
	if (!range) return;
	const mark = type.isInSet(doc.nodeAt(range.from)!.marks)!;
	const text = doc.textBetween(range.from, range.to, '\n', '\uFFFC');

	editor.commands.unsetLink();
	if (editor.state.doc.rangeHasMark(range.from, range.to, type)) return;
	const tracked = trackRange(editor, range);

	return {
		dispose: tracked.dispose,
		undo() {
			tracked.dispose();
			if (editor.isDestroyed || !editor.isEditable) {
				return "Couldn't restore the link: the editor is closed or read-only.";
			}
			const current = tracked.resolve();
			if (!current) return changed;
			const { from, to } = current;
			const { doc, tr } = editor.state;
			if (from < 0 || to <= from || to > doc.content.size ||
				doc.textBetween(from, to, '\n', '\uFFFC') !== text) return changed;

			// Check every span before dispatching. ProseMirror can silently skip
			// an excluded mark (e.g. inside code) or replace a different link.
			let conflict = false;
			doc.nodesBetween(from, to, (node, _, parent) => {
				if (!node.isInline) return;
				const existing = type.isInSet(node.marks);
				if ((existing && !mark.eq(existing)) || !parent?.type.allowsMarkType(type) ||
					node.marks.some(m => m.type !== type && m.type.excludes(type))) conflict = true;
			});
			if (conflict) return changed;
			tr.addMark(from, to, mark);
			if (tr.docChanged) editor.view.dispatch(tr);
		},
	};
}
