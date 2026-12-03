import type { Transaction } from '@tiptap/pm/state';
import { ySyncPluginKey } from '@tiptap/y-tiptap';

/**
 * Remote renders are not edits; undo/redo through the Yjs binding is.
 *
 * The editor reports an update with the ROOT transaction even when only an
 * appended transaction changed the document, so a root that changes nothing
 * itself (a selection, focus or plugin refresh followed by a normalisation)
 * is not an edit either.
 */
export function isLocalDocChange(tr: Transaction): boolean {
	if (!tr.docChanged) return false;
	const meta = tr.getMeta(ySyncPluginKey);
	return !meta?.isChangeOrigin || !!meta.isUndoRedoOperation;
}
