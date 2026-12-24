import { Extension } from '@tiptap/core';
import { Plugin, PluginKey } from '@tiptap/pm/state';
import { Decoration, DecorationSet } from '@tiptap/pm/view';
import type { Node as PMNode } from '@tiptap/pm/model';
import { findSelfMentions } from '#lib/mentions/selfMention.ts';

/**
 * Highlights the viewer's own @mentions in the item body (TASK-5031).
 *
 * Decorations only: it adds NO node and NO mark, so the persisted document,
 * the schema and the collab SCHEMA_VERSION (frozen, see
 * internal/collab/schema_version_guard_test.go) are untouched. Text in a code
 * node, or carrying a code or link mark, is skipped.
 *
 * The username is read through `getUsername` on every rebuild. A change of
 * viewer is not a document change, so the host dispatches a transaction with
 * `selfMentionKey` meta to force a rebuild.
 */
export const selfMentionKey = new PluginKey<DecorationSet>('selfMentionHighlight');

export interface SelfMentionHighlightOptions {
	getUsername: () => string;
}

function build(doc: PMNode, username: string): DecorationSet {
	if (!username) return DecorationSet.empty;
	const decos: Decoration[] = [];
	doc.descendants((node, pos, parent) => {
		if (node.type.spec.code) return false;
		if (!node.isText) return true;
		if (parent?.type.spec.code) return false;
		if (node.marks.some((m) => m.type.spec.code || m.type.name === 'code' || m.type.name === 'link')) return false;
		for (const [s, e] of findSelfMentions(node.text ?? '', username)) {
			decos.push(Decoration.inline(pos + s, pos + e, { class: 'mention-self' }));
		}
		return false;
	});
	return decos.length ? DecorationSet.create(doc, decos) : DecorationSet.empty;
}

export const SelfMentionHighlight = Extension.create<SelfMentionHighlightOptions>({
	name: 'selfMentionHighlight',

	addOptions() {
		return { getUsername: () => '' };
	},

	addProseMirrorPlugins() {
		const getUsername = () => this.options.getUsername() ?? '';
		return [
			new Plugin<DecorationSet>({
				key: selfMentionKey,
				state: {
					init: (_, state) => build(state.doc, getUsername()),
					apply: (tr, old) => (tr.docChanged || tr.getMeta(selfMentionKey) ? build(tr.doc, getUsername()) : old.map(tr.mapping, tr.doc))
				},
				props: {
					decorations: (state) => selfMentionKey.getState(state)
				}
			})
		];
	}
});
