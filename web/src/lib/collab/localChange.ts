import type { Transaction } from '@tiptap/pm/state';
import { ySyncPluginKey } from '@tiptap/y-tiptap';

/** Remote renders are not edits; undo/redo through the Yjs binding is. */
export function isLocalDocChange(tr: Transaction): boolean {
	const meta = tr.getMeta(ySyncPluginKey);
	return !meta?.isChangeOrigin || !!meta.isUndoRedoOperation;
}
