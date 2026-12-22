import { on } from 'svelte/events';
import { pushEscapeHandler, runTopEscape, topEscapePriority, ESCAPE_PRIORITY } from '$lib/stores/escapeStack';
import { hasForeignEscapeOwner, isBlockedByModal, STACK_DIALOG_ATTRIBUTE } from './viewerBackdrop';
import { isTextEntryTarget } from './textEntryTarget';

interface EscapeLayerOptions {
	/** Close the popup and put focus back on its trigger. */
	close: () => void;
	/** Leave Escape in the popup's own text field to that field. */
	fieldOwnsEscape?: boolean;
	/** False while the popup is inert behind another surface, which then owns Escape. */
	enabled?: boolean;
}

let releaseHeld: (() => void) | undefined;

/**
 * Swallows the repeats of the press that closed a popup. A native dialog under it
 * would otherwise close on the first one.
 */
function swallowHeldEscape() {
	releaseHeld?.();
	const release = () => {
		offDown();
		offUp();
		releaseHeld = undefined;
	};
	const offDown = on(document, 'keydown', (event) => {
		if (event.key !== 'Escape' || !event.repeat) return release();
		event.preventDefault();
		event.stopImmediatePropagation();
	}, { capture: true });
	const offUp = on(document, 'keyup', release, { capture: true });
	releaseHeld = release;
}

/**
 * Makes a popup close on Escape wherever focus is, for as long as it is mounted.
 *
 * It joins the escape stack as a menu. Only some routes run the stack, and they skip
 * text fields, so it also listens on the document, ahead of every other handler. One
 * press closes one layer: the event stops here, so a dialog around the popup stays open,
 * and a surface above keeps its own.
 */
export function escapeLayer(node: HTMLElement, options: EscapeLayerOptions) {
	let opts = options;
	node.setAttribute(STACK_DIALOG_ATTRIBUTE, '');
	let leave: (() => void) | undefined;
	function sync() {
		if (opts.enabled === false) {
			leave?.();
			leave = undefined;
			return;
		}
		leave ??= pushEscapeHandler(() => {
			opts.close();
			return true;
		}, ESCAPE_PRIORITY.menu);
	}
	sync();
	const off = on(document, 'keydown', (event) => {
		if (!leave || event.key !== 'Escape' || event.isComposing) return;
		if (hasForeignEscapeOwner(node) || isBlockedByModal(node, event)) return;
		if (topEscapePriority() !== ESCAPE_PRIORITY.menu) return;
		const target = event.target as HTMLElement | null;
		if (!event.repeat) {
			if (opts.fieldOwnsEscape && node.contains(target) && isTextEntryTarget(target)) return;
			if (!runTopEscape(event)) return;
			swallowHeldEscape();
		}
		event.preventDefault();
		// Another open layer listens on the document too.
		event.stopImmediatePropagation();
	}, { capture: true });
	return {
		update(next: EscapeLayerOptions) {
			opts = next;
			sync();
		},
		destroy() {
			off();
			leave?.();
		}
	};
}
