// The detail panes open on a phone (PLAN-2105 / TASK-2131, TASK-5313).
//
// At ≤768px the pane (PaneHost's `.item-pane`) covers the list between the
// header and the bottom bar. Two things outside the pane need to know:
//
//  • The pages make what the pane covers `inert`, so the hidden list and the
//    banners leave the focus order and the screen-reader tree. The bars stay
//    live: nothing covers them.
//  • The header's Back acts on the pane first. The header is rendered by the
//    layout, above the pane's host, so the pane hands its handlers up here.
//
// A stack rather than one slot: on a client route change the incoming PaneHost
// can register before the outgoing one is released, and that release must not
// drop the incoming pane.
import { untrack } from 'svelte';

export interface PhonePane {
	/** Undo one drill, or close the pane when there is none. */
	back: () => void;
	/** Close the pane, however deep it is. */
	close: () => void;
}

// Raw: entries are compared by identity, and a deep $state would proxy them.
let panes = $state.raw<PhonePane[]>([]);

export const paneOverlay = {
	/** True while a pane is open on a phone. */
	get mobileOverlayActive(): boolean {
		return panes.length > 0;
	},
	/** The pane that is open on a phone, if any. */
	get top(): PhonePane | undefined {
		return panes.at(-1);
	},
	/**
	 * Register an open pane; call the returned function when it closes. PaneHost
	 * calls both from an `$effect`, so the reads are untracked: a tracked one
	 * would make the effect depend on what it writes and re-run forever
	 * (`effect_update_depth_exceeded`), which left the pane empty (BUG-2284).
	 */
	enter(pane: PhonePane): () => void {
		// Its own object, so one release cannot drop another registration.
		const entry = { ...pane };
		panes = [...untrack(() => panes), entry];
		return () => {
			panes = untrack(() => panes).filter((p) => p !== entry);
		};
	},
};
