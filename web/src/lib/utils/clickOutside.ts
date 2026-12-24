/**
 * Instance-scoped outside-click action (PLAN-2290 Phase 2).
 *
 * Listens on capture-phase `pointerdown`, NOT `click`: a row handler that
 * mutates state can detach the row before a window `click` listener runs,
 * making `node.contains(target)` false and slamming the menu shut on the
 * same interaction (BUG-2281's detach hazard — previously papered over
 * with stopPropagation on every row). pointerdown fires before any click
 * handler mutates state, so containment checks see the live DOM.
 *
 * Instance-scoped by design: each consumer checks ITS OWN node (+ extras),
 * never a shared class — sibling menus must not cross-close each other.
 *
 * On touch, the tap that closes a menu does nothing else (BUG-5312): a phone's
 * menu covers part of a page of links, and tapping beside it is how you put it
 * away. A mouse press still goes on to what is under it, as before.
 */
interface ClickOutsideOptions {
	enabled?: boolean;
	/** Called when a pointerdown lands outside the node and all extras. */
	onOutside: () => void;
	/** Additional containers that count as "inside" (trigger element,
	 *  portaled sub-popovers like EmojiPicker). */
	extra?: () => (Element | null | undefined)[];
	/** Evaluated per event — return true to skip the outside-close (e.g.
	 *  while a drag interaction is in flight; cf. the TopBar pill drags). */
	suppress?: () => boolean;
}

/**
 * Drops the mouse events, focus and click the browser makes from the finger now
 * down. It lives on the window, not in the action: closing the menu has usually
 * destroyed the action by the time the finger lifts.
 */
function swallowTap() {
	const off = () => {
		window.removeEventListener('touchend', end, true);
		window.removeEventListener('touchcancel', off, true);
	};
	const end = (e: TouchEvent) => {
		// A second finger can lift first; stay until the last one has.
		if (!e.touches?.length) off();
		// A finger that scrolled makes no click, and its touchend cannot be cancelled.
		if (e.cancelable) e.preventDefault();
	};
	window.addEventListener('touchend', end, { capture: true, passive: false });
	window.addEventListener('touchcancel', off, true);
}

export function clickOutside(node: HTMLElement, options: ClickOutsideOptions) {
	let opts = options;

	function onPointerDown(e: PointerEvent) {
		if (opts.enabled === false) return;
		if (opts.suppress?.()) return;
		const target = e.target as Element | null;
		if (!target) return;
		if (node.contains(target)) return;
		for (const el of opts.extra?.() ?? []) {
			if (el && el.contains(target)) return;
		}
		if (e.pointerType === 'touch') swallowTap();
		opts.onOutside();
	}

	document.addEventListener('pointerdown', onPointerDown, true);
	return {
		update(next: ClickOutsideOptions) {
			opts = next;
		},
		destroy() {
			document.removeEventListener('pointerdown', onPointerDown, true);
		}
	};
}
