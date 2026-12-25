import { visibleArea } from './visibleArea';

export const GAP = 8;
const SCROLL_TOLERANCE = 1;

export interface CaretVerticalBounds {
	top: number;
	bottom: number;
}

export interface CaretReveal {
	/**
	 * Scroll so `caret` ends above `limit`. With `top`, the highest y that is not
	 * covered, a target that starts above it is brought down too.
	 */
	reveal(editorDom: HTMLElement, caret: CaretVerticalBounds, limit: number, top?: number): void;
	release(): void;
}

// End room per scroller. Two editors on one page share a scroller, so the original
// padding comes back only when the last of them lets go.
const endRooms = new WeakMap<HTMLElement, { originalPaddingBottom: string; holders: Set<object> }>();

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

/**
 * The y range of `el`'s scroller that nothing covers: below the phone header and the
 * sticky headers it scrolls under, above the keyboard.
 */
export function readableBand(el: HTMLElement): { top: number; bottom: number } {
	const scroller = findScroller(el);
	const page = !scroller || scroller === document.scrollingElement;
	const box = page ? null : scroller.getBoundingClientRect();
	const areaTop = visibleArea()?.top ?? 0;
	const top = Math.max(0, areaTop, box?.top ?? 0);
	// From the visible area, not the bar's rect: the bar may not have followed the scroll yet.
	const bar = document.querySelector<HTMLElement>('.context-bar');
	const barBottom = bar ? areaTop + bar.offsetHeight : 0;
	let covered = 0;
	for (let node: Element | null = el; node && node !== scroller; node = node.parentElement) {
		for (let prev = node.previousElementSibling; prev; prev = prev.previousElementSibling) {
			const style = getComputedStyle(prev);
			if (style.position !== 'sticky') continue;
			const inset = parseFloat(style.top);
			if (!Number.isNaN(inset)) covered = Math.max(covered, inset + prev.getBoundingClientRect().height);
		}
	}
	return { top: Math.max(top + covered, barBottom), bottom: Math.min(visibleBottom(), box?.bottom ?? Infinity) };
}

export function createCaretReveal(): CaretReveal {
	let padded: HTMLElement | null = null;
	const holder = {};

	function release(): void {
		if (!padded) return;
		const room = endRooms.get(padded);
		room?.holders.delete(holder);
		if (room && room.holders.size === 0) {
			padded.style.paddingBottom = room.originalPaddingBottom;
			endRooms.delete(padded);
		}
		padded = null;
	}

	function reveal(editorDom: HTMLElement, caret: CaretVerticalBounds, limit: number, top?: number): void {
		const overlap = caret.bottom + GAP - limit;
		const hiddenAbove = top !== undefined && caret.top < top;
		if (overlap <= 0 && !hiddenAbove) return;

		const scroller = findScroller(editorDom);
		if (!scroller) return;

		if (hiddenAbove) {
			scroller.scrollTop -= top + GAP - caret.top;
			return;
		}

		const scrollerTop =
			scroller === document.scrollingElement
				? 0
				: Math.max(0, scroller.getBoundingClientRect().top);
		const by = Math.min(overlap, caret.top - (top ?? scrollerTop) - GAP);
		if (by <= 0) return;

		if (padded && padded !== scroller) release();

		const before = scroller.scrollTop;
		scroller.scrollTop = before + by;
		const moved = scroller.scrollTop - before;
		const shortfall = by - moved;

		if (shortfall > SCROLL_TOLERANCE) {
			// Add temporary room at the end of the scroller rather than inside the
			// editor so nothing above or below the editor shifts on screen; a tap
			// that blurs the editor still lands on its intended target.
			if (!padded) {
				padded = scroller;
				const room = endRooms.get(scroller) ?? {
					originalPaddingBottom: scroller.style.paddingBottom,
					holders: new Set<object>()
				};
				room.holders.add(holder);
				endRooms.set(scroller, room);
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
