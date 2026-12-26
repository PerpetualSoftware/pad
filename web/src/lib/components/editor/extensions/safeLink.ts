// The editor's link mark. Shared by the live editor (Editor.svelte) and
// (TASK-2198) the headless materializer bundle, so anything that changes the
// SCHEMA, renderHTML or markdown serialization belongs here, and nothing DOM-
// or component-dependent may be imported into this module.
import { mergeAttributes, type Attributes } from '@tiptap/core';
import Link, { isAllowedUri } from '@tiptap/extension-link';
import { FOLLOWS_TITLE_PREFIX } from '#lib/utils/followsTitle.ts';

// Extend Link to render data-href instead of href in the editor DOM.
// This prevents mobile browsers from navigating when tapping links —
// no href attribute means nothing for the browser to follow.
// Mark attributes still store href, so markdown serialization and the
// link popover work unchanged.
//
// The follows-title marker (BUG-3315, FOLLOWS_TITLE_PREFIX in #lib/utils/markdown.ts)
// is dropped from the DOM too: it is the title AS LOADED, which after a rename
// is stale, so it must not show as a tooltip. The mark attribute itself is kept,
// because the save reads it. A title a user wrote is rendered as before.
//
// A table Markdown cannot express was stored with this DOM form of its links, so an
// anchor with only a data-href is read as a link too (BUG-5352), under the same address
// check as an href. The selector stays a plain `a[data-href]`, and the test for an href
// is in getAttrs: htmlProse.ts reads the selectors and lets no tag through on one it
// does not understand.
export const SafeLink = Link.extend({
	addAttributes() {
		const parent: Attributes = this.parent?.() ?? {};
		return {
			...parent,
			href: {
				...parent.href,
				parseHTML: (element: HTMLElement) => element.getAttribute('href') ?? element.getAttribute('data-href'),
			},
		};
	},
	parseHTML() {
		const { protocols, defaultProtocol } = this.options;
		return [
			...(this.parent?.() ?? []),
			{
				tag: 'a[data-href]',
				getAttrs: (element) => {
					if (element.hasAttribute('href')) return false;
					const href = element.getAttribute('data-href');
					const allowed =
						!!href &&
						this.options.isAllowedUri(href, {
							defaultValidate: (url) => !!isAllowedUri(url, protocols),
							protocols,
							defaultProtocol,
						});
					return allowed ? null : false;
				},
			},
		];
	},
	renderHTML({ HTMLAttributes }) {
		const merged = mergeAttributes(this.options.HTMLAttributes, HTMLAttributes);
		const { href, title, ...rest } = merged;
		const marker = typeof title === 'string' && title.startsWith(FOLLOWS_TITLE_PREFIX);
		return ['a', { ...rest, ...(marker || title == null ? {} : { title }), 'data-href': href }, 0];
	},
});

export const SAFE_LINK_OPTIONS = {
	openOnClick: false,
	autolink: true,
	linkOnPaste: true,
	HTMLAttributes: { class: 'editor-link', target: null, rel: null },
};
