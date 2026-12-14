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

/**
 * The CSS `top` that places a `position: fixed` element at `clientY`.
 *
 * With the on-screen keyboard up, WebKit on iOS scrolls the window while client
 * coordinates start at the top of the visible area, so `top` is measured from
 * `offsetTop - (pageTop - scrollY)` pixels higher up. Elsewhere `pageTop` equals
 * `scrollY + offsetTop`, making the adjustment zero. CSS `bottom` needs no such
 * change because it still counts from `innerHeight`.
 */
export function fixedTop(clientY: number): number {
	const vv = window.visualViewport;
	if (!vv) return clientY;
	return clientY + (vv.offsetTop - (vv.pageTop - window.scrollY));
}
