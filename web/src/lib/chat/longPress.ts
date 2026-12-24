// A touch long-press (TASK-4044 PR 3b): `onLong` fires once the pointer has been
// down 500 ms without moving or ending. A short tap does nothing, and a mouse
// never long-presses (it has the visible More button). The click some phones send as
// the finger lifts is part of the press, so it goes no further.

export const LONG_PRESS_MS = 500;
const MOVE_SLOP_PX = 10;

export function longPress(
	node: HTMLElement,
	onLong: () => void,
	options: {
		ignore?: (e: PointerEvent) => boolean;
		/** A control that arms the press all the same, such as a link that covers the node. */
		through?: string;
		/** The press is armed: a finger is down and may turn out to be holding. */
		onDown?: () => void;
	} = {}
) {
	let timer: ReturnType<typeof setTimeout> | null = null;
	let x = 0;
	let y = 0;
	// The finger that long-pressed may still be down, or its click still to come.
	let fired = false;
	const settle = () => {
		fired = false;
		window.removeEventListener('click', click, true);
		window.removeEventListener('pointerdown', settle, true);
	};
	// It lands on whatever is under the finger by then, which can be what `onLong` opened.
	// A key press is a click too, with no detail, and is nobody's leftover.
	const click = (e: MouseEvent) => {
		if (e.detail === 0) return;
		settle();
		e.preventDefault();
		e.stopPropagation();
	};
	const cancel = () => {
		if (timer !== null) clearTimeout(timer);
		timer = null;
		window.removeEventListener('scroll', cancel, true);
	};
	const down = (e: PointerEvent) => {
		cancel();
		const target = e.target instanceof Element ? e.target : null;
		const control = target?.closest('a, button, input, textarea, select, option, [contenteditable]:not([contenteditable="false"]), [role="button"]');
		const selection = window.getSelection();
		if (e.pointerType === 'mouse' || options.ignore?.(e) ||
			(control && !(options.through && control.matches(options.through))) ||
			(selection && !selection.isCollapsed)) return;
		x = e.clientX;
		y = e.clientY;
		window.addEventListener('scroll', cancel, true);
		timer = setTimeout(() => {
			cancel();
			fired = true;
			window.addEventListener('click', click, true);
			window.addEventListener('pointerdown', settle, true);
			onLong();
		}, LONG_PRESS_MS);
		options.onDown?.();
	};
	const move = (e: PointerEvent) => {
		if (timer !== null && Math.hypot(e.clientX - x, e.clientY - y) > MOVE_SLOP_PX) cancel();
	};
	// The OS may raise its own callout / context menu on the same press (r5 H4);
	// while a press is armed, or just taken, that would sit on top of ours.
	const ctx = (e: Event) => {
		if (timer !== null || fired) e.preventDefault();
	};
	node.addEventListener('pointerdown', down);
	node.addEventListener('contextmenu', ctx);
	node.addEventListener('pointermove', move);
	node.addEventListener('pointerup', cancel);
	node.addEventListener('pointercancel', cancel);
	return {
		update(next: () => void) {
			onLong = next;
		},
		destroy() {
			cancel();
			settle();
			node.removeEventListener('pointerdown', down);
			node.removeEventListener('contextmenu', ctx);
			node.removeEventListener('pointermove', move);
			node.removeEventListener('pointerup', cancel);
			node.removeEventListener('pointercancel', cancel);
		}
	};
}
