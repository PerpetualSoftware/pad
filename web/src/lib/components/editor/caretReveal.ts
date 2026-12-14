import { visibleArea } from './visibleArea';

const GAP = 8;
const SCROLL_TOLERANCE = 1;

export interface CaretVerticalBounds {
	top: number;
	bottom: number;
}

export interface CaretReveal {
	reveal(editorDom: HTMLElement, caret: CaretVerticalBounds, limit: number): void;
	release(): void;
}

/**
 * Lowest visible y in layout (getBoundingClientRect) coordinates, clamped to
 * both the layout viewport and the visual viewport.
 */
export function visibleBottom(): number {
	const area = visibleArea();
	return area ? Math.min(window.innerHeight, area.bottom) : window.innerHeight;
}

function findScroller(editorDom: HTMLElement): HTMLElement | null {
	let fallback: HTMLElement | null = null;
	let el = editorDom.parentElement;
	while (el) {
		const style = getComputedStyle(el);
		const oy = style.overflowY;
		if (oy === 'auto' || oy === 'scroll') {
			if (el.scrollHeight > el.clientHeight) return el;
			if (!fallback) fallback = el;
		}
		if (style.position === 'fixed') break;
		el = el.parentElement;
	}
	if (fallback) return fallback;
	const root = document.scrollingElement;
	return root instanceof HTMLElement ? root : null;
}

export function createCaretReveal(): CaretReveal {
	let padded: { el: HTMLElement; originalPaddingBottom: string } | null = null;

	function release(): void {
		if (!padded) return;
		padded.el.style.paddingBottom = padded.originalPaddingBottom;
		padded = null;
	}

	function reveal(editorDom: HTMLElement, caret: CaretVerticalBounds, limit: number): void {
		const overlap = caret.bottom + GAP - limit;
		if (overlap <= 0) return;

		const scroller = findScroller(editorDom);
		if (!scroller) return;

		const scrollerTop =
			scroller === document.scrollingElement
				? 0
				: Math.max(0, scroller.getBoundingClientRect().top);
		const by = Math.min(overlap, caret.top - scrollerTop - GAP);
		if (by <= 0) return;

		if (padded && padded.el !== scroller) release();

		const before = scroller.scrollTop;
		scroller.scrollTop = before + by;
		const moved = scroller.scrollTop - before;
		const shortfall = by - moved;

		if (shortfall > SCROLL_TOLERANCE) {
			// Add temporary room at the end of the scroller rather than inside the
			// editor so nothing above or below the editor shifts on screen; a tap
			// that blurs the editor still lands on its intended target.
			if (!padded) {
				padded = { el: scroller, originalPaddingBottom: scroller.style.paddingBottom };
			}
			// Content shorter than the scroller leaves unfilled height that padding has
			// to use up before it scrolls anything, and scrollHeight hides how much. Pad
			// by a full height, so it must overflow, then give back what was not needed.
			const computed = parseFloat(getComputedStyle(scroller).paddingBottom) || 0;
			const ample = computed + scroller.clientHeight + shortfall;
			scroller.style.paddingBottom = `${ample}px`;
			const spare = scroller.scrollHeight - scroller.clientHeight - (before + by);
			scroller.style.paddingBottom = `${ample - Math.max(0, spare)}px`;
			scroller.scrollTop = before + by;
		}
	}

	return { reveal, release };
}
