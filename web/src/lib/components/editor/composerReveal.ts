import { createCaretReveal, readableBand, GAP } from './caretReveal';

const TOLERANCE = 1;
/** About two lines of text with the surface's padding: less than this, and the buttons go beside it. */
const MIN_STACKED_SURFACE = 64;

export interface ComposerParts {
	/** The whole composer: surface plus action row. */
	root: HTMLElement;
	/** The text box. It scrolls inside, and its max-height reads `--ce-room`. */
	surface: HTMLElement;
	actions: HTMLElement;
}

export interface ComposerReveal {
	/** The visual viewport or the keyboard changed. */
	viewportChanged(): void;
	/** The text box took focus. */
	focused(): void;
	/** The text box changed size. */
	resized(): void;
	release(): void;
}

function caretBounds(surface: HTMLElement): DOMRect | null {
	const selection = window.getSelection();
	const node = selection?.focusNode;
	if (!selection || !node || !surface.contains(node)) return null;
	const range = document.createRange();
	range.setStart(node, selection.focusOffset);
	const rect = range.getClientRects()[0];
	if (rect?.height) return rect;
	// An empty line has no text box: use its block.
	const block = node instanceof Element ? (node.children[selection.focusOffset] ?? node) : node.parentElement;
	return block?.getBoundingClientRect() ?? null;
}

/** Keeps a whole composer, submit button included, above the on-screen keyboard. */
export function createComposerReveal({ root, surface, actions }: ComposerParts, keyboardUp: () => boolean): ComposerReveal {
	const page = createCaretReveal();
	const line = createCaretReveal();
	// Set by the first reveal of a keyboard session, null while the keyboard is down.
	let last: { top: number; bottom: number; width: number } | null = null;

	function release(): void {
		page.release();
		line.release();
		root.style.removeProperty('--ce-room');
		root.style.flexDirection = root.style.alignItems = '';
		last = null;
	}

	const active = () => keyboardUp() && root.contains(document.activeElement);

	function show(): void {
		const band = readableBand(root);
		const free = band.bottom - band.top - 2 * GAP;
		const stacked = free - actions.offsetHeight - (parseFloat(getComputedStyle(root).rowGap) || 0);
		const beside = stacked < MIN_STACKED_SURFACE;
		const room = `${Math.max(beside ? free : stacked, actions.offsetHeight)}px`;
		root.style.flexDirection = beside ? 'row' : '';
		root.style.alignItems = beside ? 'flex-end' : '';
		const refit = root.style.getPropertyValue('--ce-room') !== room;
		if (refit) root.style.setProperty('--ce-room', room);
		if (refit && surface.scrollHeight > surface.clientHeight) {
			const caret = caretBounds(surface);
			const box = surface.getBoundingClientRect();
			if (caret) line.reveal(surface.firstElementChild as HTMLElement, caret, box.bottom, box.top);
		}
		const box = root.getBoundingClientRect();
		// With no room for both ends, the button's end wins over the header.
		const top = Math.min(band.top, band.bottom - box.height - 2 * GAP);
		page.reveal(root, box, band.bottom, top);
		last = { top, bottom: band.bottom, width: window.innerWidth };
	}

	return {
		viewportChanged() {
			if (!keyboardUp()) return release();
			if (!active()) return;
			if (last && last.width === window.innerWidth) {
				// A keyboard that slides up in steps finds the composer where the last step
				// left it. Anywhere else, the reader has scrolled: leave the page alone.
				const box = root.getBoundingClientRect();
				const inPlace = box.top >= last.top - TOLERANCE && box.bottom <= last.bottom + TOLERANCE;
				if (!inPlace) {
					last.bottom = readableBand(root).bottom;
					return;
				}
			}
			show();
		},
		focused() {
			if (active()) show();
		},
		resized() {
			if (!active()) return;
			const box = root.getBoundingClientRect();
			const band = readableBand(root);
			if (box.bottom > band.top && box.top < band.bottom) show();
		},
		release
	};
}
