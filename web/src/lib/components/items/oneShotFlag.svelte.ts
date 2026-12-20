// A flag that turns itself off: `trigger()` sets it, and it clears on `clear()`
// or after `ms`, whichever comes first. Used for one-shot visual cues such as
// the floating Edit button's shake (IDEA-5053), where the CSS `animationend`
// normally clears it and the timer covers the case where no animation runs
// (reduced motion) or the element goes away mid-animation.

export interface OneShotFlag {
	readonly active: boolean;
	/** Sets the flag. Returns false, changing nothing, if it is already set. */
	trigger(): boolean;
	/** Clears the flag and its timer. Safe to call at any time. */
	clear(): void;
}

export function createOneShotFlag(ms: number): OneShotFlag {
	let active = $state(false);
	let timer: ReturnType<typeof setTimeout> | null = null;

	function clear() {
		active = false;
		if (timer !== null) {
			clearTimeout(timer);
			timer = null;
		}
	}

	function trigger(): boolean {
		if (active) return false;
		active = true;
		timer = setTimeout(clear, ms);
		return true;
	}

	return {
		get active() {
			return active;
		},
		trigger,
		clear,
	};
}
