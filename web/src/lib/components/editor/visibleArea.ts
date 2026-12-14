/**
 * The part of the page the visual viewport shows, in client (getBoundingClientRect)
 * coordinates. Null without a visualViewport.
 *
 * Not from offsetTop and offsetLeft: with the keyboard up, WebKit on iOS scrolls the
 * window and offsetTop repeats scrollY, while client coordinates already start at the top
 * of the visible area. By the standard pageTop is scrollY plus offsetTop, so the
 * difference below is the true offset in both.
 */
export function visibleArea(): { top: number; left: number; right: number; bottom: number } | null {
	const vv = window.visualViewport;
	if (!vv) return null;
	const top = vv.pageTop - window.scrollY;
	const left = vv.pageLeft - window.scrollX;
	return { top, left, right: left + vv.width, bottom: top + vv.height };
}
