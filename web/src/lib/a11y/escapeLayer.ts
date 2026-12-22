import { on } from 'svelte/events';
import { pushEscapeHandler, runTopEscape, topEscapePriority, ESCAPE_PRIORITY } from '$lib/stores/escapeStack';
import { hasForeignEscapeOwner, isBlockedByModal, STACK_DIALOG_ATTRIBUTE } from './viewerBackdrop';
import { isTextEntryTarget } from './textEntryTarget';

interface EscapeLayerOptions {
	/** Close the popup and put focus back on its trigger. */
	close: () => void;
	/** Leave Escape in the popup's own text field to that field. */
	fieldOwnsEscape?: boolean;
}

/**
 * Makes a popup close on Escape wherever focus is, for as long as it is mounted.
 *
 * It joins the escape stack as a menu. Only some routes run the stack, and they skip
 * text fields, so it also listens on the document, ahead of every other handler. One
 * press closes one layer: the event stops here, and a surface above keeps its own.
 */
export function escapeLayer(node: HTMLElement, options: EscapeLayerOptions) {
	let opts = options;
	node.setAttribute(STACK_DIALOG_ATTRIBUTE, '');
	const unregister = pushEscapeHandler(() => {
		opts.close();
		return true;
	}, ESCAPE_PRIORITY.menu);
	const off = on(document, 'keydown', (event) => {
		if (event.key !== 'Escape' || event.isComposing) return;
		if (hasForeignEscapeOwner() || isBlockedByModal(node, event)) return;
		if (topEscapePriority() !== ESCAPE_PRIORITY.menu) return;
		const target = event.target as HTMLElement | null;
		if (!event.repeat) {
			if (opts.fieldOwnsEscape && node.contains(target) && isTextEntryTarget(target)) return;
			if (!runTopEscape(event)) return;
		}
		event.preventDefault();
		// Another open layer listens on the document too.
		event.stopImmediatePropagation();
	}, { capture: true });
	return {
		update(next: EscapeLayerOptions) {
			opts = next;
		},
		destroy() {
			off();
			unregister();
		}
	};
}
